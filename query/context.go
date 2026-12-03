package query

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"sync"
)

// ContextExecutor is an Executor that can also run a statement under a
// context - a connection, a transaction, *sql.DB or *sql.Tx - so a
// cancelled request or a passed deadline stops the query in the driver.
type ContextExecutor interface {
	QueryContext(ctx context.Context, query string, bindings ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, bindings ...any) *sql.Row
	ExecContext(ctx context.Context, query string, bindings ...any) (sql.Result, error)
}

// WithContext binds ctx to an executor: every statement run through the
// result runs under ctx. An executor without context methods is still
// guarded - a query is refused once ctx is done - though the driver
// cannot interrupt one already running. Binding again replaces the
// context rather than stacking a second one.
func WithContext(ctx context.Context, executor Executor) Executor {
	if ctx == nil || executor == nil {
		return executor
	}
	if bound, ok := executor.(*boundExecutor); ok {
		executor = bound.executor
	}
	return &boundExecutor{ctx: ctx, executor: executor}
}

// ContextOf returns the context WithContext bound to an executor, or nil
// for an executor that has none.
func ContextOf(executor Executor) context.Context {
	if bound, ok := executor.(*boundExecutor); ok {
		return bound.ctx
	}
	return nil
}

// Unbound returns the executor WithContext wrapped, or the executor
// itself when it was never bound.
func Unbound(executor Executor) Executor {
	if bound, ok := executor.(*boundExecutor); ok {
		return bound.executor
	}
	return executor
}

type boundExecutor struct {
	ctx      context.Context
	executor Executor
}

func (e *boundExecutor) Query(query string, bindings ...any) (*sql.Rows, error) {
	if aware, ok := e.executor.(ContextExecutor); ok {
		return aware.QueryContext(e.ctx, query, bindings...)
	}
	if err := e.ctx.Err(); err != nil {
		return nil, err
	}
	return e.executor.Query(query, bindings...)
}

func (e *boundExecutor) QueryRow(query string, bindings ...any) *sql.Row {
	if aware, ok := e.executor.(ContextExecutor); ok {
		return aware.QueryRowContext(e.ctx, query, bindings...)
	}
	if e.ctx.Err() != nil {
		return refusedRow(e.ctx)
	}
	return e.executor.QueryRow(query, bindings...)
}

// refusedRow is a *sql.Row whose Scan returns ctx's error. database/sql
// has no way to make one but running a query, so it runs one on a
// database that never connects: with ctx done, the query fails at once.
func refusedRow(ctx context.Context) *sql.Row {
	return refusingDB().QueryRowContext(ctx, "")
}

// refusingDB is opened the first time it is needed: opening a database
// starts a goroutine.
var refusingDB = sync.OnceValue(func() *sql.DB { return sql.OpenDB(refusingConnector{}) })

type refusingConnector struct{}

func (refusingConnector) Connect(ctx context.Context) (driver.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, errNoConnection
}

func (refusingConnector) Driver() driver.Driver { return refusingDriver{} }

type refusingDriver struct{}

func (refusingDriver) Open(string) (driver.Conn, error) { return nil, errNoConnection }

var errNoConnection = errors.New("query: no connection")

func (e *boundExecutor) Exec(query string, bindings ...any) (sql.Result, error) {
	if aware, ok := e.executor.(ContextExecutor); ok {
		return aware.ExecContext(e.ctx, query, bindings...)
	}
	if err := e.ctx.Err(); err != nil {
		return nil, err
	}
	return e.executor.Exec(query, bindings...)
}

// The bound executor is itself context-aware, so a caller holding one can
// still pass a narrower context for a single statement.

func (e *boundExecutor) QueryContext(ctx context.Context, query string, bindings ...any) (*sql.Rows, error) {
	return (&boundExecutor{ctx: ctx, executor: e.executor}).Query(query, bindings...)
}

func (e *boundExecutor) QueryRowContext(ctx context.Context, query string, bindings ...any) *sql.Row {
	return (&boundExecutor{ctx: ctx, executor: e.executor}).QueryRow(query, bindings...)
}

func (e *boundExecutor) ExecContext(ctx context.Context, query string, bindings ...any) (sql.Result, error) {
	return (&boundExecutor{ctx: ctx, executor: e.executor}).Exec(query, bindings...)
}

// WithContext runs the builder's statements - and those of the builders
// it nests - under ctx:
//
//	rows, err := db.Table("posts").WithContext(ctx).Where("published", true).Get()
func (b *Builder) WithContext(ctx context.Context) *Builder {
	b.executor = WithContext(ctx, b.executor)
	return b
}
