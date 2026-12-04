package database

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/genesysflow/go-genesys/query"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

func TestSQLiteDSNDefaults(t *testing.T) {
	const defaults = "_time_format=sqlite&_timezone=UTC&_busy_timeout=5000"
	cases := []struct {
		name, in, want string
		fk             bool
	}{
		{"bare path", "storage/app.db", "storage/app.db?" + defaults, false},
		{"memory", ":memory:", ":memory:?" + defaults, false},
		{"empty is a private memory database", "", ":memory:?" + defaults, false},
		{"uri keeps its parameters", "file:app.db?mode=rwc&cache=shared", "file:app.db?mode=rwc&cache=shared&" + defaults, false},
		{"trailing question mark", "app.db?", "app.db?" + defaults, false},
		{"bare path ending in an ampersand", "odd&", "odd&?" + defaults, false},
		{"query ending in an ampersand", "app.db?mode=rwc&", "app.db?mode=rwc&" + defaults, false},
		{"foreign keys", "app.db", "app.db?" + defaults + "&_foreign_keys=1", true},
		{
			"user settings win",
			"app.db?_dqs=1&_time_format=datetime&_timezone=Europe/Berlin&_timeout=100&_fk=0",
			"app.db?_dqs=1&_time_format=datetime&_timezone=Europe/Berlin&_timeout=100&_fk=0", true,
		},
		{
			"pragma spellings count as set",
			"app.db?_pragma=busy_timeout(10)&_pragma=foreign_keys(0)",
			"app.db?_pragma=busy_timeout(10)&_pragma=foreign_keys(0)&_time_format=sqlite&_timezone=UTC", true,
		},
		{
			"user query text is kept byte for byte",
			"file:a%20b.db?vfs=unix-none&_busy_timeout=1",
			"file:a%20b.db?vfs=unix-none&_busy_timeout=1&_time_format=sqlite&_timezone=UTC", false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, sqliteDSN(tc.in, tc.fk))
		})
	}
}

// sqliteManager opens a manager on a SQLite file, so every pooled
// connection shares one database.
func sqliteManager(t *testing.T, dsn string, fk bool) (*Manager, *sql.DB) {
	t.Helper()
	m := NewManager(Config{Default: "test", Connections: map[string]ConnectionConfig{
		"test": {Driver: "sqlite", Database: dsn, ForeignKeyConstraints: fk},
	}})
	t.Cleanup(func() { _ = m.Close() })
	conn := m.Connection()
	require.NoError(t, conn.Error())
	return m, conn.DB()
}

// A misspelt column used to fall back to a string literal under SQLite's
// double-quoted-string quirk, so the query matched nothing instead of
// failing. The grammars now quote with backticks, which never fall back,
// so this holds on a plain connection with SQLite's defaults.
func TestSQLiteMisspeltColumnFails(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "plain.db")) // DQS on
	require.NoError(t, err)
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE posts (id INTEGER PRIMARY KEY, title TEXT, created_at TEXT, updated_at TEXT)`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO posts (title) VALUES ('titel')`)
	require.NoError(t, err)

	noSuchColumn := func(err error) {
		t.Helper()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no such column")
	}

	n, err := query.New("sqlite", db).Table("posts").Where("titel", "titel").Count()
	noSuchColumn(err)
	assert.Zero(t, n)
	_, err = query.New("sqlite", db).Table("posts").Where("created_att", "<", "x").Delete()
	noSuchColumn(err)
	_, err = query.New("sqlite", db).Table("posts").Select("id", "titel").Get()
	noSuchColumn(err)
	_, err = query.New("sqlite", db).Table("posts").OrderBy("titel").Get()
	noSuchColumn(err)
	_, err = query.New("sqlite", db).Table("posts").Where("id", 1).Update(map[string]any{"titel": "x"})
	noSuchColumn(err)
	// A misspelt select alias in GROUP BY lumped every row into one group.
	_, err = query.New("sqlite", db).Table("posts").
		SelectRaw("substr(title, 1, 1) AS initial", "COUNT(*) AS n").
		GroupBy("intial").Get()
	noSuchColumn(err)

	// Through the ORM too.
	_, err = QueryOn[sqlitePost]("sqlite", db).Where("titel", "x").Get()
	noSuchColumn(err)

	// And in a schema index.
	_, err = db.Exec("CREATE INDEX `ix` ON `posts` (`titel`)")
	noSuchColumn(err)

	// The correct column still works.
	n, err = query.New("sqlite", db).Table("posts").Where("title", "titel").Count()
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
}

type sqlitePost struct {
	Model
	Title string `db:"title"`
}

func (sqlitePost) TableName() string { return "posts" }

// Raw SQL is the application's own: a double-quoted string in it still
// works on the framework's connections, as it did before.
func TestSQLiteRawSQLKeepsDoubleQuotedStrings(t *testing.T) {
	_, db := sqliteManager(t, filepath.Join(t.TempDir(), "app.db"), false)
	_, err := db.Exec(`CREATE TABLE posts (id INTEGER PRIMARY KEY, status TEXT)`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO posts (status) VALUES ("live")`)
	require.NoError(t, err)
	n, err := query.New("sqlite", db).Table("posts").WhereRaw(`status = "live"`).Count()
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
}

// A database may hold double-quoted string literals in its schema - in a
// default, a partial index, a view or a trigger. The framework's
// connections leave SQLite's DQS fallback on, so all of them keep working.
func TestSQLiteLegacyDQSSchemaStillLoads(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	legacy, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	_, err = legacy.Exec(`CREATE TABLE things (id INTEGER PRIMARY KEY, status TEXT DEFAULT "draft")`)
	require.NoError(t, err)
	_, err = legacy.Exec(`CREATE INDEX things_draft ON things (id) WHERE status = "draft"`)
	require.NoError(t, err)
	_, err = legacy.Exec(`CREATE VIEW drafts AS SELECT id FROM things WHERE status = "draft"`)
	require.NoError(t, err)
	_, err = legacy.Exec(`CREATE TABLE log (msg TEXT)`)
	require.NoError(t, err)
	_, err = legacy.Exec(`CREATE TRIGGER things_log AFTER INSERT ON things BEGIN INSERT INTO log (msg) VALUES ("inserted"); END`)
	require.NoError(t, err)
	require.NoError(t, legacy.Close())

	_, db := sqliteManager(t, path, false)
	_, err = db.Exec(`INSERT INTO things (id) VALUES (1)`)
	require.NoError(t, err)
	var status string
	require.NoError(t, db.QueryRow(`SELECT status FROM things WHERE id = 1`).Scan(&status))
	assert.Equal(t, "draft", status)

	var drafts int
	err = db.QueryRow(`SELECT COUNT(*) FROM drafts`).Scan(&drafts)
	require.NoError(t, err, "a view with a double-quoted literal")
	assert.Equal(t, 1, drafts)
	var msg string
	require.NoError(t, db.QueryRow(`SELECT msg FROM log`).Scan(&msg), "a trigger with a double-quoted literal")
	assert.Equal(t, "inserted", msg)
}

type sqliteTimeRow struct {
	Model
	At   time.Time  `db:"at"`
	Text time.Time  `db:"text_at"`
	Opt  *time.Time `db:"opt_at"`
}

func (sqliteTimeRow) TableName() string { return "time_rows" }

func TestSQLiteTimesAreWrittenNativelyInUTC(t *testing.T) {
	m, db := sqliteManager(t, filepath.Join(t.TempDir(), "app.db"), false)
	SetDefault(m)
	t.Cleanup(func() { SetDefault(nil) })
	_, err := db.Exec(`CREATE TABLE time_rows (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		at DATETIME, text_at TEXT, opt_at TIMESTAMP,
		created_at TIMESTAMP, updated_at TIMESTAMP)`)
	require.NoError(t, err)

	tokyo := time.FixedZone("JST", 9*3600)
	at := time.Date(2026, 12, 4, 8, 30, 0, 0, tokyo) // 2026-12-03 23:30 UTC
	withMonotonic := time.Now()                      // carries a monotonic reading
	row := &sqliteTimeRow{At: at, Text: withMonotonic, Opt: &at}
	require.NoError(t, Create(row))

	var stored, text string
	require.NoError(t, db.QueryRow(`SELECT at || '', text_at FROM time_rows`).Scan(&stored, &text))
	assert.Equal(t, "2026-12-03 23:30:00+00:00", stored)
	assert.NotContains(t, text, "m=")
	assert.True(t, strings.HasSuffix(text, "+00:00"), text)

	// SQLite's date functions understand the stored text.
	var day sql.NullString
	require.NoError(t, db.QueryRow(`SELECT date(at) FROM time_rows`).Scan(&day))
	assert.Equal(t, "2026-12-03", day.String)

	// A bound time in another zone compares as the same instant, through
	// the query builder and through raw SQL.
	n, err := query.New("sqlite", db).Table("time_rows").Where("at", ">=", at).Count()
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	n, err = query.New("sqlite", db).Table("time_rows").Where("at", ">", at.Add(-time.Minute)).Count()
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	var raw int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM time_rows WHERE at > ?`, at.Add(time.Minute).In(time.UTC)).Scan(&raw))
	assert.Equal(t, 0, raw)
	_, err = db.Exec(`UPDATE time_rows SET opt_at = ? WHERE id = 1`, at.Add(time.Hour))
	require.NoError(t, err)
	require.NoError(t, db.QueryRow(`SELECT opt_at || '' FROM time_rows`).Scan(&stored))
	assert.Equal(t, "2026-12-04 00:30:00+00:00", stored)

	// The ORM reads back what it wrote, TEXT column included.
	found, err := Find[sqliteTimeRow](row.ID)
	require.NoError(t, err)
	assert.True(t, found.At.Equal(at), found.At)
	assert.True(t, found.Text.Equal(withMonotonic.Round(0)), "%v vs %v", found.Text, withMonotonic)
	require.NotNil(t, found.Opt)
	assert.True(t, found.Opt.Equal(at.Add(time.Hour)))
}

// Rows written before the change hold Go's time.String() form, monotonic
// reading included; they must stay readable.
func TestSQLiteReadsLegacyTimeStrings(t *testing.T) {
	m, db := sqliteManager(t, filepath.Join(t.TempDir(), "app.db"), false)
	SetDefault(m)
	t.Cleanup(func() { SetDefault(nil) })
	_, err := db.Exec(`CREATE TABLE time_rows (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		at DATETIME, text_at TEXT, opt_at TIMESTAMP,
		created_at TIMESTAMP, updated_at TIMESTAMP)`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO time_rows (at, text_at, opt_at, created_at, updated_at) VALUES
		('2026-12-04 19:26:26 +0000 UTC',
		 '2026-12-04 19:26:26.123 +0100 CET m=+0.401234567',
		 '2026-12-04 19:26:26.5 +0000 UTC m=+12.5',
		 '2026-12-04 19:26:26 +0000 UTC', '2026-12-04 19:26:26 +0000 UTC')`)
	require.NoError(t, err)

	found, err := Query[sqliteTimeRow]().First()
	require.NoError(t, err)
	want := time.Date(2026, 12, 4, 19, 26, 26, 0, time.UTC)
	assert.True(t, found.At.Equal(want), found.At)
	assert.True(t, found.Text.Equal(want.Add(-time.Hour).Add(123*time.Millisecond)), found.Text)
	require.NotNil(t, found.Opt)
	assert.True(t, found.Opt.Equal(want.Add(500*time.Millisecond)), found.Opt)
}

func TestSQLiteBusyTimeoutDefault(t *testing.T) {
	_, db := sqliteManager(t, filepath.Join(t.TempDir(), "app.db"), false)
	var timeout int
	require.NoError(t, db.QueryRow(`PRAGMA busy_timeout`).Scan(&timeout))
	assert.Equal(t, DefaultSQLiteBusyTimeout, timeout)

	_, db = sqliteManager(t, filepath.Join(t.TempDir(), "other.db")+"?_busy_timeout=250", false)
	require.NoError(t, db.QueryRow(`PRAGMA busy_timeout`).Scan(&timeout))
	assert.Equal(t, 250, timeout)
}

// A second writer waits for the first one's lock instead of failing at
// once with SQLITE_BUSY - two queue workers on one database file.
func TestSQLiteSecondWriterWaitsForLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	_, first := sqliteManager(t, path, false)
	_, err := first.Exec(`CREATE TABLE jobs (id INTEGER PRIMARY KEY, reserved INTEGER)`)
	require.NoError(t, err)
	_, err = first.Exec(`INSERT INTO jobs (reserved) VALUES (0)`)
	require.NoError(t, err)

	other := NewManager(Config{Default: "w", Connections: map[string]ConnectionConfig{"w": {Driver: "sqlite", Database: path}}})
	t.Cleanup(func() { _ = other.Close() })
	second := other.Connection().DB()

	ctx := context.Background()
	holder, err := first.Conn(ctx)
	require.NoError(t, err)
	defer holder.Close()
	_, err = holder.ExecContext(ctx, `BEGIN IMMEDIATE`)
	require.NoError(t, err)
	_, err = holder.ExecContext(ctx, `UPDATE jobs SET reserved = 1`)
	require.NoError(t, err)

	done := make(chan error, 1)
	go func() {
		_, err := second.Exec(`UPDATE jobs SET reserved = 2`)
		done <- err
	}()
	time.Sleep(100 * time.Millisecond)
	_, err = holder.ExecContext(ctx, `COMMIT`)
	require.NoError(t, err)
	require.NoError(t, <-done)
}

// ForeignKeyConstraints used to run PRAGMA foreign_keys on whichever
// pooled connection Exec happened to use; every connection needs it.
func TestSQLiteForeignKeysOnEveryPooledConnection(t *testing.T) {
	_, db := sqliteManager(t, filepath.Join(t.TempDir(), "app.db"), true)
	ctx := context.Background()
	var conns []*sql.Conn
	for range 3 {
		c, err := db.Conn(ctx)
		require.NoError(t, err)
		conns = append(conns, c)
	}
	for i, c := range conns {
		var on int
		require.NoError(t, c.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&on))
		assert.Equal(t, 1, on, "connection %d", i)
		_ = c.Close()
	}
}
