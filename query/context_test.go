package query_test

import (
	"context"
	"database/sql"
	"testing"

	"github.com/genesysflow/go-genesys/query"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// countingExecutor is an executor without context methods that counts
// the statements it was handed.
type countingExecutor struct {
	*sqliteExecutor
	statements int
}

func (e *countingExecutor) Query(q string, bindings ...any) (*sql.Rows, error) {
	e.statements++
	return e.sqliteExecutor.Query(q, bindings...)
}

func (e *countingExecutor) QueryRow(q string, bindings ...any) *sql.Row {
	e.statements++
	return e.sqliteExecutor.QueryRow(q, bindings...)
}

func (e *countingExecutor) Exec(q string, bindings ...any) (sql.Result, error) {
	e.statements++
	return e.sqliteExecutor.Exec(q, bindings...)
}

// An executor that cannot take a context still refuses every kind of
// statement once the context is done - single-row ones included.
func TestWithContextGuardsAnExecutorWithoutContextMethods(t *testing.T) {
	exec := &countingExecutor{sqliteExecutor: newTestDB(t)}
	seedUsers(t, exec.sqliteExecutor)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := query.New("sqlite", exec).Table("users").WithContext(ctx).Count()
	assert.ErrorIs(t, err, context.Canceled)
	_, err = query.New("sqlite", exec).Table("users").WithContext(ctx).Get()
	assert.ErrorIs(t, err, context.Canceled)
	_, err = query.New("sqlite", exec).Table("users").WithContext(ctx).Where("id", 1).Update(map[string]any{"name": "x"})
	assert.ErrorIs(t, err, context.Canceled)
	assert.Zero(t, exec.statements, "nothing reached the database")

	count, err := query.New("sqlite", exec).Table("users").WithContext(context.Background()).Count()
	require.NoError(t, err)
	assert.Positive(t, count)
}
