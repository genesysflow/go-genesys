// Package database provides SQLC-compatible database connection management.
package database

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/genesysflow/go-genesys/contracts"
	"github.com/genesysflow/go-genesys/telemetry"
	"go.opentelemetry.io/otel/trace"
)

// Config represents database configuration.
type Config struct {
	// Default connection name.
	Default string `yaml:"default" json:"default"`

	// Connections defines all database connections.
	Connections map[string]ConnectionConfig `yaml:"connections" json:"connections"`
}

// ConnectionConfig represents a single database connection configuration.
type ConnectionConfig struct {
	// Driver is the database driver (pgsql, mysql/mariadb, sqlite).
	// MySQL needs the driver registered by the application:
	//
	//	import _ "github.com/go-sql-driver/mysql"
	Driver string `yaml:"driver" json:"driver"`

	// Host is the database host.
	Host string `yaml:"host" json:"host"`

	// Port is the database port.
	Port int `yaml:"port" json:"port"`

	// Database is the database name.
	Database string `yaml:"database" json:"database"`

	// Username for authentication.
	Username string `yaml:"username" json:"username"`

	// Password for authentication.
	Password string `yaml:"password" json:"password"`

	// SSLMode for PostgreSQL connections.
	SSLMode string `yaml:"sslmode" json:"sslmode"`

	// MaxOpenConns sets the maximum open connections.
	MaxOpenConns int `yaml:"max_open_conns" json:"max_open_conns"`

	// MaxIdleConns sets the maximum idle connections.
	MaxIdleConns int `yaml:"max_idle_conns" json:"max_idle_conns"`

	// ConnMaxLifetime is the maximum connection lifetime.
	ConnMaxLifetime time.Duration `yaml:"conn_max_lifetime" json:"conn_max_lifetime"`

	// ConnMaxIdleTime is the maximum idle time for connections.
	ConnMaxIdleTime time.Duration `yaml:"conn_max_idle_time" json:"conn_max_idle_time"`

	// ConnectRetry is how long opening the connection keeps retrying
	// the initial ping before giving up, backing off from 200ms up to
	// 2s between attempts. It covers a database (or the network path to
	// it) that is not ready yet when the application starts - e.g. a
	// fresh pod whose NetworkPolicy has not been applied for the first
	// second. Zero means the default (15s); a negative value disables
	// retries, so a single failed ping fails the connection.
	ConnectRetry time.Duration `yaml:"connect_retry" json:"connect_retry"`

	// Prefix for table names.
	Prefix string `yaml:"prefix" json:"prefix"`

	// ForeignKeyConstraints enables foreign key constraints (SQLite).
	ForeignKeyConstraints bool `yaml:"foreign_key_constraints" json:"foreign_key_constraints"`

	// ReadHosts, when set, routes read queries (Query/QueryRow) to
	// replica pools on these hosts, round-robin, while writes and
	// transactions stay on Host - Laravel's read/write connections.
	// Reads inside a transaction always hit the primary, so
	// read-your-own-write consistency holds wherever it matters.
	// Entries may be "host" or "host:port".
	ReadHosts []string `yaml:"read_hosts" json:"read_hosts"`
}

// Manager is the database manager that handles multiple connections.
// It provides SQLC-compatible *sql.DB instances for type-safe database access.
type Manager struct {
	config      Config
	connections map[string]*Connection
	mu          sync.RWMutex

	// query listeners (see listen.go)
	listenMu       sync.RWMutex
	queryListeners []func(QueryEvent)
}

// NewManager creates a new database manager.
func NewManager(config Config) *Manager {
	return &Manager{
		config:      config,
		connections: make(map[string]*Connection),
	}
}

// Connection returns a connection by name.
// If no name is provided, the default connection is returned.
//
// Connections are opened lazily on first use, and the first open
// retries its ping for up to ConnectRetry (15s by default) before
// giving up. A failed open is not cached: the next call tries again,
// so while the database is really down every call to Connection blocks
// for up to the retry budget before returning the failed connection.
// Set ConnectRetry negative where that wait is unacceptable.
func (m *Manager) Connection(name ...string) contracts.Connection {
	connName := m.config.Default
	if len(name) > 0 && name[0] != "" {
		connName = name[0]
	}

	m.mu.RLock()
	if conn, ok := m.connections[connName]; ok {
		m.mu.RUnlock()
		return conn
	}
	m.mu.RUnlock()

	// Create new connection
	conn, err := m.makeConnection(connName)
	if err != nil {
		// Return connection with error state. The failing DB handle makes
		// every method - including QueryRow, which cannot return an error -
		// surface the connection error instead of dereferencing a nil DB.
		return &Connection{
			name: connName,
			err:  err,
			db:   sql.OpenDB(failingConnector{err: err}),
		}
	}

	// Re-check under the write lock: a concurrent first call may have
	// opened the same connection. Keep the stored one and close ours so
	// the losing pool doesn't leak for the process lifetime.
	m.mu.Lock()
	if existing, ok := m.connections[connName]; ok {
		m.mu.Unlock()
		conn.db.Close()
		return existing
	}
	m.connections[connName] = conn
	m.mu.Unlock()

	return conn
}

// failingConnector is a database/sql connector whose every connection
// attempt reports the original connection error; error-state
// Connections carry one so no code path sees a nil *sql.DB.
type failingConnector struct{ err error }

func (c failingConnector) Connect(context.Context) (driver.Conn, error) { return nil, c.err }
func (c failingConnector) Driver() driver.Driver                        { return failingDriver(c) }

type failingDriver struct{ err error }

func (d failingDriver) Open(string) (driver.Conn, error) { return nil, d.err }

// makeConnection creates a new database connection.
func (m *Manager) makeConnection(name string) (*Connection, error) {
	config, ok := m.config.Connections[name]
	if !ok {
		return nil, fmt.Errorf("database connection [%s] not configured", name)
	}

	dsn := buildDSN(config)
	driverName := mapDriver(config.Driver)

	db, err := sql.Open(driverName, dsn)
	if err != nil {
		return nil, fmt.Errorf("failed to open database: %w", err)
	}

	// Configure connection pool
	if config.MaxOpenConns > 0 {
		db.SetMaxOpenConns(config.MaxOpenConns)
	}
	if config.MaxIdleConns > 0 {
		db.SetMaxIdleConns(config.MaxIdleConns)
	}
	if config.ConnMaxLifetime > 0 {
		db.SetConnMaxLifetime(config.ConnMaxLifetime)
	}
	if config.ConnMaxIdleTime > 0 {
		db.SetConnMaxIdleTime(config.ConnMaxIdleTime)
	}

	// Verify connection, waiting out a database that is not reachable yet.
	if err := pingWithRetry(db, config.ConnectRetry); err != nil {
		db.Close()
		return nil, err
	}

	// Enable foreign keys for SQLite
	if config.Driver == "sqlite" && config.ForeignKeyConstraints {
		_, _ = db.Exec("PRAGMA foreign_keys = ON")
	}

	conn := &Connection{
		name:    name,
		driver:  config.Driver,
		db:      db,
		prefix:  config.Prefix,
		manager: m,
	}

	// Open one replica pool per read host.
	for _, host := range config.ReadHosts {
		readConfig := config
		readConfig.Host = host
		if h, p, err := net.SplitHostPort(host); err == nil {
			readConfig.Host = h
			if port, err := strconv.Atoi(p); err == nil {
				readConfig.Port = port
			}
		}
		readDB, err := sql.Open(driverName, buildDSN(readConfig))
		if err != nil {
			db.Close()
			for _, r := range conn.readDBs {
				r.Close()
			}
			return nil, fmt.Errorf("failed to open read replica %q: %w", host, err)
		}
		if config.MaxOpenConns > 0 {
			readDB.SetMaxOpenConns(config.MaxOpenConns)
		}
		if config.MaxIdleConns > 0 {
			readDB.SetMaxIdleConns(config.MaxIdleConns)
		}
		conn.readDBs = append(conn.readDBs, readDB)
	}

	return conn, nil
}

// Connect-retry tuning. Variables rather than constants so tests can
// shrink them.
var (
	defaultConnectRetry        = 15 * time.Second
	connectRetryInitialBackoff = 200 * time.Millisecond
	connectRetryMaxBackoff     = 2 * time.Second
	// connectPingTimeout bounds a single ping attempt; near the end of
	// the budget it shrinks to what is left, but never below
	// connectPingMinTimeout, so the last attempt can still fail with the
	// driver's own error rather than a context deadline.
	connectPingTimeout    = 5 * time.Second
	connectPingMinTimeout = 1 * time.Second
)

// pingWithRetry pings db until it answers or the retry budget is spent.
// A zero budget means defaultConnectRetry; a negative one means a
// single attempt. The returned error wraps the last ping error, so the
// real cause (e.g. "connect: connection refused") reaches the caller.
func pingWithRetry(db *sql.DB, budget time.Duration) error {
	if budget < 0 {
		ctx, cancel := context.WithTimeout(context.Background(), connectPingTimeout)
		defer cancel()
		if err := db.PingContext(ctx); err != nil {
			return fmt.Errorf("failed to ping database: %w", err)
		}
		return nil
	}
	if budget == 0 {
		budget = defaultConnectRetry
	}

	start := time.Now()
	deadline := start.Add(budget)
	backoff := connectRetryInitialBackoff
	attempts := 0
	for {
		attempts++
		timeout := connectPingTimeout
		if remaining := time.Until(deadline); remaining < timeout {
			timeout = max(remaining, connectPingMinTimeout)
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		err := db.PingContext(ctx)
		cancel()
		if err == nil {
			return nil
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return fmt.Errorf("failed to ping database after %s (%d attempts): %w",
				time.Since(start).Round(time.Millisecond), attempts, err)
		}
		// The last wait is cut short so one attempt lands at the deadline.
		time.Sleep(min(backoff, remaining))
		backoff = min(backoff*2, connectRetryMaxBackoff)
	}
}

// Raw executes a raw SQL query.
func (m *Manager) Raw(sqlQuery string, bindings ...any) (*sql.Rows, error) {
	// Connection() never returns nil; a failed connection carries its
	// error and surfaces it from Query.
	return m.Connection().Query(sqlQuery, bindings...)
}

// Select executes a raw select query.
func (m *Manager) Select(sqlQuery string, bindings ...any) (*sql.Rows, error) {
	return m.Raw(sqlQuery, bindings...)
}

// Insert executes a raw insert query.
func (m *Manager) Insert(sqlQuery string, bindings ...any) (sql.Result, error) {
	return m.Connection().Exec(sqlQuery, bindings...)
}

// Update executes a raw update query.
func (m *Manager) Update(sqlQuery string, bindings ...any) (sql.Result, error) {
	return m.Insert(sqlQuery, bindings...)
}

// Delete executes a raw delete query.
func (m *Manager) Delete(sqlQuery string, bindings ...any) (sql.Result, error) {
	return m.Insert(sqlQuery, bindings...)
}

// Statement executes a raw statement.
func (m *Manager) Statement(sqlQuery string, bindings ...any) (sql.Result, error) {
	return m.Insert(sqlQuery, bindings...)
}

// Transaction runs a callback in a database transaction.
func (m *Manager) Transaction(fn func(tx contracts.Transaction) error) error {
	return m.Connection().Transaction(fn)
}

// BeginTransaction starts a new database transaction.
func (m *Manager) BeginTransaction() (contracts.Transaction, error) {
	return m.Connection().BeginTransaction()
}

// GetDefaultConnection returns the default connection name.
func (m *Manager) GetDefaultConnection() string {
	return m.config.Default
}

// SetDefaultConnection sets the default connection name.
func (m *Manager) SetDefaultConnection(name string) {
	m.config.Default = name
}

// GetConfig returns the configuration for a connection.
func (m *Manager) GetConfig(name ...string) (ConnectionConfig, bool) {
	connName := m.config.Default
	if len(name) > 0 && name[0] != "" {
		connName = name[0]
	}

	config, ok := m.config.Connections[connName]
	return config, ok
}

// Disconnect disconnects from the given connection.
func (m *Manager) Disconnect(name ...string) error {
	connName := m.config.Default
	if len(name) > 0 && name[0] != "" {
		connName = name[0]
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if conn, ok := m.connections[connName]; ok {
		if err := conn.Close(); err != nil {
			return err
		}
		delete(m.connections, connName)
	}

	return nil
}

// Reconnect reconnects to the given connection.
func (m *Manager) Reconnect(name ...string) (contracts.Connection, error) {
	connName := m.config.Default
	if len(name) > 0 && name[0] != "" {
		connName = name[0]
	}

	// Disconnect first
	_ = m.Disconnect(connName)

	// Create new connection
	conn, err := m.makeConnection(connName)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	m.connections[connName] = conn
	m.mu.Unlock()

	return conn, nil
}

// Close closes all connections.
func (m *Manager) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	var lastErr error
	for name, conn := range m.connections {
		if err := conn.Close(); err != nil {
			lastErr = err
		}
		delete(m.connections, name)
	}

	return lastErr
}

// buildDSN builds a connection string from configuration.
func buildDSN(config ConnectionConfig) string {
	switch config.Driver {
	case "pgsql", "postgres", "postgresql":
		sslMode := config.SSLMode
		if sslMode == "" {
			sslMode = "disable"
		}
		if config.Port == 0 {
			config.Port = 5432
		}
		return fmt.Sprintf(
			"host=%s port=%d user=%s password=%s dbname=%s sslmode=%s",
			config.Host, config.Port, config.Username, config.Password, config.Database, sslMode,
		)

	case "sqlite", "sqlite3":
		return config.Database

	case "mysql", "mariadb":
		if config.Port == 0 {
			config.Port = 3306
		}
		// parseTime makes DATETIME/TIMESTAMP columns scan into time.Time.
		// clientFoundRows makes UPDATE report matched rows rather than
		// changed rows, so an update writing identical values is not
		// mistaken for a missing row (the ORM maps 0 to ErrNotFound).
		return fmt.Sprintf(
			"%s:%s@tcp(%s:%d)/%s?parseTime=true&charset=utf8mb4&loc=UTC&clientFoundRows=true",
			config.Username, config.Password, config.Host, config.Port, config.Database,
		)

	default:
		return ""
	}
}

// mapDriver maps driver names to Go sql driver names.
func mapDriver(driver string) string {
	switch driver {
	case "pgsql", "postgres", "postgresql":
		return "postgres"
	case "sqlite", "sqlite3":
		return "sqlite"
	case "mysql", "mariadb":
		return "mysql"
	default:
		return driver
	}
}

// Connection represents a database connection.
// It wraps *sql.DB and implements the DBTX interface expected by SQLC.
type Connection struct {
	name    string
	driver  string
	db      *sql.DB
	prefix  string
	err     error
	manager *Manager // for query listeners; nil on error connections

	// Read/write splitting (see ConnectionConfig.ReadHosts): reads
	// round-robin over the replica pools, writes and transactions stay
	// on the primary db.
	readDBs   []*sql.DB
	readIndex atomic.Uint64
}

// readDB picks the handle for a read query: a replica pool when
// configured, the primary otherwise.
func (c *Connection) readDB() *sql.DB {
	if len(c.readDBs) == 0 {
		return c.db
	}
	n := c.readIndex.Add(1)
	return c.readDBs[int(n)%len(c.readDBs)]
}

// Name returns the connection name.
func (c *Connection) Name() string {
	return c.name
}

// Driver returns the driver name.
func (c *Connection) Driver() string {
	return c.driver
}

// DB returns the underlying *sql.DB.
// Use this to pass to SQLC-generated New() functions.
func (c *Connection) DB() *sql.DB {
	return c.db
}

// Prefix returns the table prefix.
func (c *Connection) Prefix() string {
	return c.prefix
}

// Query executes a raw query.
func (c *Connection) Query(sqlQuery string, bindings ...any) (*sql.Rows, error) {
	if c.err != nil {
		return nil, c.err
	}
	start := time.Now()
	rows, err := c.readDB().Query(sqlQuery, bindings...)
	c.fireQueryEvent(sqlQuery, bindings, start, err)
	return rows, err
}

// QueryContext executes a raw query with context.
func (c *Connection) QueryContext(ctx context.Context, sqlQuery string, bindings ...any) (*sql.Rows, error) {
	if c.err != nil {
		return nil, c.err
	}
	ctx, span := startQuery(ctx, c.name, c.driver, sqlQuery)
	start := time.Now()
	rows, err := c.readDB().QueryContext(ctx, sqlQuery, bindings...)
	c.fireQueryEvent(sqlQuery, bindings, start, err)
	telemetry.End(span, err)
	return rows, err
}

// QueryRow executes a query that returns at most one row.
func (c *Connection) QueryRow(sqlQuery string, bindings ...any) *sql.Row {
	start := time.Now()
	row := c.readDB().QueryRow(sqlQuery, bindings...)
	c.fireQueryEvent(sqlQuery, bindings, start, nil)
	return row
}

// QueryRowContext executes a query that returns at most one row with context.
func (c *Connection) QueryRowContext(ctx context.Context, sqlQuery string, bindings ...any) *sql.Row {
	ctx, span := startQuery(ctx, c.name, c.driver, sqlQuery)
	start := time.Now()
	row := c.readDB().QueryRowContext(ctx, sqlQuery, bindings...)
	c.fireQueryEvent(sqlQuery, bindings, start, row.Err())
	telemetry.End(span, row.Err())
	return row
}

// Exec executes a raw statement.
func (c *Connection) Exec(sqlQuery string, bindings ...any) (sql.Result, error) {
	if c.err != nil {
		return nil, c.err
	}
	start := time.Now()
	result, err := c.db.Exec(sqlQuery, bindings...)
	c.fireQueryEvent(sqlQuery, bindings, start, err)
	return result, err
}

// ExecContext executes a raw statement with context.
func (c *Connection) ExecContext(ctx context.Context, sqlQuery string, bindings ...any) (sql.Result, error) {
	if c.err != nil {
		return nil, c.err
	}
	ctx, span := startQuery(ctx, c.name, c.driver, sqlQuery)
	start := time.Now()
	result, err := c.db.ExecContext(ctx, sqlQuery, bindings...)
	c.fireQueryEvent(sqlQuery, bindings, start, err)
	telemetry.End(span, err)
	return result, err
}

// Prepare prepares a statement.
func (c *Connection) Prepare(sqlQuery string) (*sql.Stmt, error) {
	if c.err != nil {
		return nil, c.err
	}
	return c.db.Prepare(sqlQuery)
}

// PrepareContext prepares a statement with context.
func (c *Connection) PrepareContext(ctx context.Context, sqlQuery string) (*sql.Stmt, error) {
	if c.err != nil {
		return nil, c.err
	}
	return c.db.PrepareContext(ctx, sqlQuery)
}

// BeginTransaction starts a transaction.
func (c *Connection) BeginTransaction() (contracts.Transaction, error) {
	if c.err != nil {
		return nil, c.err
	}
	tx, err := c.db.Begin()
	if err != nil {
		return nil, err
	}
	return &Transaction{tx: tx, conn: c}, nil
}

// BeginTx starts a transaction with options.
func (c *Connection) BeginTx(ctx context.Context, opts *sql.TxOptions) (contracts.Transaction, error) {
	if c.err != nil {
		return nil, c.err
	}
	tx, err := c.db.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &Transaction{tx: tx, conn: c}, nil
}

// Transaction runs a callback in a transaction.
func (c *Connection) Transaction(fn func(tx contracts.Transaction) error) error {
	tx, err := c.BeginTransaction()
	if err != nil {
		return err
	}

	defer func() {
		if r := recover(); r != nil {
			_ = tx.Rollback()
			panic(r)
		}
	}()

	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}

	return tx.Commit()
}

// Close closes the connection, including any read replica pools.
func (c *Connection) Close() error {
	if c.err != nil {
		return c.err
	}
	for _, readDB := range c.readDBs {
		_ = readDB.Close()
	}
	return c.db.Close()
}

// Ping verifies the connection is alive.
func (c *Connection) Ping() error {
	if c.err != nil {
		return c.err
	}
	return c.db.Ping()
}

// PingContext verifies the connection is alive with context.
func (c *Connection) PingContext(ctx context.Context) error {
	if c.err != nil {
		return c.err
	}
	return c.db.PingContext(ctx)
}

// Error returns any error from connection creation.
func (c *Connection) Error() error {
	return c.err
}

// Transaction represents an active database transaction.
// It implements the DBTX interface expected by SQLC.
type Transaction struct {
	tx   *sql.Tx
	conn *Connection // the connection it began on, for tracing
}

// startQuery begins a span for a statement the transaction runs.
func (t *Transaction) startQuery(ctx context.Context, sqlQuery string) (context.Context, trace.Span) {
	if t.conn == nil {
		return startQuery(ctx, "", "", sqlQuery)
	}
	return startQuery(ctx, t.conn.name, t.conn.driver, sqlQuery)
}

// Query executes a query within the transaction.
func (t *Transaction) Query(sqlQuery string, bindings ...any) (*sql.Rows, error) {
	return t.tx.Query(sqlQuery, bindings...)
}

// QueryContext executes a query within the transaction with context.
func (t *Transaction) QueryContext(ctx context.Context, sqlQuery string, bindings ...any) (*sql.Rows, error) {
	ctx, span := t.startQuery(ctx, sqlQuery)
	rows, err := t.tx.QueryContext(ctx, sqlQuery, bindings...)
	telemetry.End(span, err)
	return rows, err
}

// QueryRow executes a query that returns at most one row.
func (t *Transaction) QueryRow(sqlQuery string, bindings ...any) *sql.Row {
	return t.tx.QueryRow(sqlQuery, bindings...)
}

// QueryRowContext executes a query that returns at most one row with context.
func (t *Transaction) QueryRowContext(ctx context.Context, sqlQuery string, bindings ...any) *sql.Row {
	ctx, span := t.startQuery(ctx, sqlQuery)
	row := t.tx.QueryRowContext(ctx, sqlQuery, bindings...)
	telemetry.End(span, row.Err())
	return row
}

// Exec executes a statement within the transaction.
func (t *Transaction) Exec(sqlQuery string, bindings ...any) (sql.Result, error) {
	return t.tx.Exec(sqlQuery, bindings...)
}

// ExecContext executes a statement within the transaction with context.
func (t *Transaction) ExecContext(ctx context.Context, sqlQuery string, bindings ...any) (sql.Result, error) {
	ctx, span := t.startQuery(ctx, sqlQuery)
	result, err := t.tx.ExecContext(ctx, sqlQuery, bindings...)
	telemetry.End(span, err)
	return result, err
}

// Prepare prepares a statement within the transaction.
func (t *Transaction) Prepare(sqlQuery string) (*sql.Stmt, error) {
	return t.tx.Prepare(sqlQuery)
}

// PrepareContext prepares a statement within the transaction with context.
func (t *Transaction) PrepareContext(ctx context.Context, sqlQuery string) (*sql.Stmt, error) {
	return t.tx.PrepareContext(ctx, sqlQuery)
}

// Tx returns the underlying *sql.Tx.
// Use this to pass to SQLC-generated New() functions.
func (t *Transaction) Tx() *sql.Tx {
	return t.tx
}

// Commit commits the transaction.
func (t *Transaction) Commit() error {
	return t.tx.Commit()
}

// Rollback rolls back the transaction.
func (t *Transaction) Rollback() error {
	return t.tx.Rollback()
}
