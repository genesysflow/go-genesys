package database

import (
	"context"

	"github.com/genesysflow/go-genesys/contracts"
	"github.com/genesysflow/go-genesys/query"
)

// TxScope pins ORM operations to a specific executor - typically a
// database transaction. Every package-level helper accepts an optional
// trailing scope, so writes inside a Transaction callback are
// all-or-nothing:
//
//	err := database.WithinTransaction(func(tx *database.TxScope) error {
//	    order := &Order{Total: 100}
//	    if err := database.Create(order, tx); err != nil {
//	        return err // rolls back
//	    }
//	    return database.AttachScoped(tx, order, "Tags", tag)
//	})
//
// Calling a helper without a scope uses the default connection, as
// before.
type TxScope struct {
	driver   string
	executor query.Executor
	ctx      context.Context
}

// NewScope pins ORM helpers to an arbitrary executor and driver -
// useful for transactions begun manually or non-default connections.
func NewScope(driver string, executor query.Executor) *TxScope {
	return &TxScope{driver: driver, executor: executor}
}

// Context runs ORM operations under ctx: a cancelled request or a passed
// deadline stops the query in the driver, and a transaction begun by
// InTransaction(ctx, ...) is joined.
//
//	post, err := database.Find[Post](id, database.Context(ctx))
//	posts, err := database.Query[Post](database.Context(ctx)).With("Author").Get()
//
// Each model still runs on its own connection.
func Context(ctx context.Context) *TxScope {
	return &TxScope{ctx: ctx}
}

// WithContext is the scope with every statement run under ctx.
func (s *TxScope) WithContext(ctx context.Context) *TxScope {
	scoped := *s
	scoped.ctx = ctx
	return &scoped
}

// Context returns the context the scope runs under, or nil.
func (s *TxScope) Context() context.Context { return s.ctx }

// Driver returns the scope's driver name.
func (s *TxScope) Driver() string { return s.driver }

// Executor returns the scope's executor, bound to the scope's context.
func (s *TxScope) Executor() query.Executor { return query.WithContext(s.ctx, s.executor) }

// WithinTransaction begins a transaction on the default connection,
// runs fn with a scope bound to it, and commits - or rolls back when fn
// returns an error or panics. Laravel's DB::transaction for the ORM.
func WithinTransaction(fn func(tx *TxScope) error) error {
	conn := mustDefault().Connection()
	return conn.Transaction(func(tx contracts.Transaction) error {
		return fn(NewScope(conn.Driver(), tx))
	})
}

// executorFor resolves the driver and executor for an operation: the
// scope's executor when it has one; otherwise the transaction its context
// carries for the model's connection, or that connection itself. The
// result runs under the scope's context.
func executorFor[T any](scope []*TxScope) (string, query.Executor) {
	var s *TxScope
	if len(scope) > 0 {
		s = scope[0]
	}
	if s != nil && s.executor != nil {
		return s.driver, query.WithContext(s.ctx, s.executor)
	}
	driver, conn := connectionFor[T]()
	if s == nil || s.ctx == nil {
		return driver, conn
	}
	if tx := transactionIn(s.ctx, conn.(contracts.Connection).Name()); tx != nil {
		return driver, query.WithContext(s.ctx, tx)
	}
	return driver, query.WithContext(s.ctx, conn)
}

// txKey keys a context's transaction by connection name, so a model on
// another connection does not run inside it.
type txKey struct{ connection string }

func transactionIn(ctx context.Context, connection string) contracts.Transaction {
	tx, _ := ctx.Value(txKey{connection}).(contracts.Transaction)
	return tx
}

// InTransaction runs fn in a transaction on the default connection, with
// that transaction carried by the context fn receives: every ORM call
// given database.Context(ctx) inside fn joins it. It commits when fn
// returns nil and rolls back when fn returns an error or panics.
//
//	err := database.InTransaction(ctx, func(ctx context.Context) error {
//	    if err := database.Create(order, database.Context(ctx)); err != nil {
//	        return err // rolls back
//	    }
//	    return database.Create(&Payment{OrderID: order.ID}, database.Context(ctx))
//	})
//
// An InTransaction inside fn, on the same connection, joins the outer one
// rather than beginning another.
func InTransaction(ctx context.Context, fn func(ctx context.Context) error) error {
	return InTransactionOn(ctx, "", fn)
}

// InTransactionOn is InTransaction on a named connection.
func InTransactionOn(ctx context.Context, connection string, fn func(ctx context.Context) error) (err error) {
	conn := mustDefault().Connection(connection)
	if conn.Error() != nil {
		return conn.Error()
	}
	if transactionIn(ctx, conn.Name()) != nil {
		return fn(ctx)
	}

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if r := recover(); r != nil {
			_ = tx.Rollback()
			panic(r)
		}
	}()

	if err := fn(context.WithValue(ctx, txKey{conn.Name()}, tx)); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}
