package database_test

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/genesysflow/go-genesys/clock"
	"github.com/genesysflow/go-genesys/database"
	"github.com/genesysflow/go-genesys/query"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func cancelled() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

// A cancelled context stops every kind of ORM call before it reaches the
// database, through database.Context and through WithContext alike.
func TestContextStopsEveryKindOfQuery(t *testing.T) {
	setupBlog(t)
	alice, _ := seedBlog(t)
	scope := database.Context(cancelled())

	calls := map[string]func() error{
		"Find": func() error { _, err := database.Find[Author](alice.ID, scope); return err },
		"All":  func() error { _, err := database.All[Author](scope); return err },
		"Get":  func() error { _, err := database.Query[Author](scope).Get(); return err },
		"WithContext": func() error {
			_, err := database.Query[Author]().WithContext(cancelled()).Get()
			return err
		},
		"Count":  func() error { _, err := database.Query[Author](scope).Count(); return err },
		"Exists": func() error { _, err := database.Query[Author](scope).Exists(); return err },
		"Paginate": func() error {
			_, err := database.Query[Author](scope).Paginate(1, 10)
			return err
		},
		"Chunk": func() error {
			return database.Query[Author](scope).Chunk(10, func([]Author) error { return nil })
		},
		"Create": func() error { return database.Create(&Author{Name: "Carol"}, scope) },
		"Update": func() error {
			alice.Name = "Alicia"
			return database.Update(alice, scope)
		},
		"Delete":     func() error { return database.Delete[Author](alice.ID, scope) },
		"LoadScoped": func() error { return database.LoadScoped(scope, alice, "Posts") },
		"Query.Update": func() error {
			_, err := database.Query[Author](scope).Where("id", alice.ID).Update(map[string]any{"name": "A"})
			return err
		},
		"InTransaction": func() error {
			return database.InTransaction(cancelled(), func(context.Context) error { return nil })
		},
	}
	for name, call := range calls {
		err := call()
		assert.ErrorIs(t, err, context.Canceled, name)
	}

	// Nothing was written.
	fresh, err := database.Find[Author](alice.ID)
	require.NoError(t, err)
	assert.Equal(t, "Alice", fresh.Name)
	count, err := database.Query[Author]().Count()
	require.NoError(t, err)
	assert.Equal(t, int64(2), count)
}

type ctxKey struct{}

// recorder runs statements on a real connection and notes the context
// each one ran under.
type recorder struct {
	inner query.Executor
	mu    sync.Mutex
	seen  []any
}

func (r *recorder) note(ctx context.Context) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seen = append(r.seen, ctx.Value(ctxKey{}))
}

func (r *recorder) Query(q string, b ...any) (*sql.Rows, error) {
	r.note(context.Background())
	return r.inner.Query(q, b...)
}
func (r *recorder) QueryRow(q string, b ...any) *sql.Row {
	r.note(context.Background())
	return r.inner.QueryRow(q, b...)
}
func (r *recorder) Exec(q string, b ...any) (sql.Result, error) {
	r.note(context.Background())
	return r.inner.Exec(q, b...)
}
func (r *recorder) QueryContext(ctx context.Context, q string, b ...any) (*sql.Rows, error) {
	r.note(ctx)
	return r.inner.Query(q, b...)
}
func (r *recorder) QueryRowContext(ctx context.Context, q string, b ...any) *sql.Row {
	r.note(ctx)
	return r.inner.QueryRow(q, b...)
}
func (r *recorder) ExecContext(ctx context.Context, q string, b ...any) (sql.Result, error) {
	r.note(ctx)
	return r.inner.Exec(q, b...)
}

// The queries that eager-load relations run under the query's context
// too, not just the first one.
func TestWithContextReachesEagerLoads(t *testing.T) {
	setupBlog(t)
	seedBlog(t)

	rec := &recorder{inner: database.Default().Connection()}
	ctx := context.WithValue(context.Background(), ctxKey{}, "request")
	authors, err := database.QueryOn[Author]("sqlite", rec).WithContext(ctx).With("Posts", "Posts.Tags").Get()
	require.NoError(t, err)
	require.Len(t, authors, 2)

	// Authors, their posts, then the posts' tags through the pivot.
	require.GreaterOrEqual(t, len(rec.seen), 3)
	for i, value := range rec.seen {
		assert.Equal(t, "request", value, "statement %d", i)
	}
}

func TestInTransactionCommitsAndRollsBack(t *testing.T) {
	setupBlog(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	require.NoError(t, database.InTransaction(ctx, func(ctx context.Context) error {
		if err := database.Create(&Author{Name: "Kept"}, database.Context(ctx)); err != nil {
			return err
		}
		// Reads inside see the transaction's own writes.
		found, err := database.FirstWhere[Author]("name", "Kept", database.Context(ctx))
		if err != nil {
			return err
		}
		assert.NotZero(t, found.ID)

		// A nested transaction joins the outer one.
		return database.InTransaction(ctx, func(ctx context.Context) error {
			return database.Create(&Author{Name: "Nested"}, database.Context(ctx))
		})
	}))

	failure := errors.New("payment declined")
	err := database.InTransaction(ctx, func(ctx context.Context) error {
		if err := database.Create(&Author{Name: "Dropped"}, database.Context(ctx)); err != nil {
			return err
		}
		return failure
	})
	assert.ErrorIs(t, err, failure)

	names, err := database.Query[Author]().OrderBy("name").Get()
	require.NoError(t, err)
	var got []string
	for _, author := range names {
		got = append(got, author.Name)
	}
	assert.Equal(t, []string{"Kept", "Nested"}, got)
}

// Ledger lives on another connection.
type Ledger struct {
	database.Model
	Note string `db:"note"`
}

func (Ledger) ConnectionName() string { return "ledger" }

// A transaction on one connection does not capture a model that lives on
// another: its write stands when the transaction rolls back.
func TestInTransactionLeavesOtherConnectionsAlone(t *testing.T) {
	manager := database.NewManager(database.Config{
		Default: "main",
		Connections: map[string]database.ConnectionConfig{
			"main":   {Driver: "sqlite", Database: ":memory:"},
			"ledger": {Driver: "sqlite", Database: ":memory:"},
		},
	})
	t.Cleanup(func() {
		database.SetDefault(nil)
		manager.Close()
	})
	database.SetDefault(manager)
	_, err := manager.Statement(`CREATE TABLE authors (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT, created_at TIMESTAMP, updated_at TIMESTAMP)`)
	require.NoError(t, err)
	_, err = manager.Connection("ledger").Exec(`CREATE TABLE ledgers (id INTEGER PRIMARY KEY AUTOINCREMENT, note TEXT, created_at TIMESTAMP, updated_at TIMESTAMP)`)
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	failure := errors.New("abort")
	err = database.InTransaction(ctx, func(ctx context.Context) error {
		require.NoError(t, database.Create(&Author{Name: "Rolled back"}, database.Context(ctx)))
		require.NoError(t, database.Create(&Ledger{Note: "kept"}, database.Context(ctx)))
		return failure
	})
	assert.ErrorIs(t, err, failure)

	authors, err := database.Query[Author]().Count()
	require.NoError(t, err)
	assert.Zero(t, authors)
	ledgers, err := database.Query[Ledger]().Count()
	require.NoError(t, err)
	assert.Equal(t, int64(1), ledgers)
}

// Model timestamps read the framework's clock, so a test can pin them.
func TestTimestampsFollowTheClock(t *testing.T) {
	setupBlog(t)
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	now := clock.Freeze(t, at)

	author := &Author{Name: "Clocked"}
	require.NoError(t, database.Create(author))
	now.Travel(time.Hour)
	author.Name = "Clocked again"
	require.NoError(t, database.Update(author))

	fresh, err := database.Find[Author](author.ID)
	require.NoError(t, err)
	assert.True(t, fresh.CreatedAt.Equal(at), fresh.CreatedAt)
	assert.True(t, fresh.UpdatedAt.Equal(at.Add(time.Hour)), fresh.UpdatedAt)
}

// A single-row query that fails at once - its context already done - is
// reported to query listeners as failed.
func TestQueryRowContextReportsItsErrorToListeners(t *testing.T) {
	manager := database.NewManager(database.Config{
		Default:     "main",
		Connections: map[string]database.ConnectionConfig{"main": {Driver: "sqlite", Database: ":memory:"}},
	})
	t.Cleanup(func() { manager.Close() })
	var events []database.QueryEvent
	manager.Listen(func(event database.QueryEvent) { events = append(events, event) })

	row := manager.Connection("").QueryRowContext(cancelled(), "SELECT 1")
	require.ErrorIs(t, row.Err(), context.Canceled)
	require.Len(t, events, 1)
	assert.ErrorIs(t, events[0].Err, context.Canceled)
}

// Without a database, loading a model by type is an error, not a panic -
// a worker reports it and carries on.
func TestFindByTypeWithoutADatabase(t *testing.T) {
	previous := database.Default()
	database.SetDefault(nil)
	t.Cleanup(func() { database.SetDefault(previous) })

	_, err := database.FindByType(context.Background(), reflect.TypeFor[Ledger](), 1)
	assert.ErrorContains(t, err, "no default manager")
}

// A failed statement's span records the failure's type, not the driver's
// message, which can quote a row's values.
func TestQuerySpansLeaveDriverMessagesOut(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	ctx, parent := provider.Tracer("test").Start(context.Background(), "request")
	defer parent.End()

	manager := database.NewManager(database.Config{
		Default:     "main",
		Connections: map[string]database.ConnectionConfig{"main": {Driver: "sqlite", Database: ":memory:"}},
	})
	t.Cleanup(func() { manager.Close() })
	_, err := manager.Connection("").ExecContext(ctx, "DELETE FROM secret_ledger")
	require.ErrorContains(t, err, "secret_ledger", "the caller gets the driver's message")

	spans := recorder.Ended()
	require.Len(t, spans, 1)
	assert.Equal(t, "query failed", spans[0].Status().Description)
	for _, event := range spans[0].Events() {
		for _, attr := range event.Attributes {
			assert.NotContains(t, attr.Value.String(), "secret_ledger")
		}
	}
	var errorType string
	for _, attr := range spans[0].Attributes() {
		if attr.Key == "error.type" {
			errorType = attr.Value.AsString()
		}
	}
	assert.NotEmpty(t, errorType)
}
