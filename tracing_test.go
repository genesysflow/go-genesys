package genesys

import (
	"context"
	nethttp "net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/genesysflow/go-genesys/client"
	"github.com/genesysflow/go-genesys/console"
	"github.com/genesysflow/go-genesys/container"
	"github.com/genesysflow/go-genesys/contracts"
	"github.com/genesysflow/go-genesys/database"
	"github.com/genesysflow/go-genesys/http"
	"github.com/genesysflow/go-genesys/queue"
	"github.com/genesysflow/go-genesys/telemetry"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

func recordingProvider(t *testing.T) (*sdktrace.TracerProvider, *tracetest.SpanRecorder) {
	t.Helper()
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	return provider, recorder
}

func spanNamed(t *testing.T, spans []sdktrace.ReadOnlySpan, name string) sdktrace.ReadOnlySpan {
	t.Helper()
	for _, span := range spans {
		if span.Name() == name {
			return span
		}
	}
	var names []string
	for _, span := range spans {
		names = append(names, span.Name())
	}
	require.Failf(t, "no span", "no span named %q among %q", name, names)
	return nil
}

type tracedWidget struct {
	database.Model
	Name string `db:"name"`
}

// tracedJob records the trace it ran in.
type tracedJob struct{}

var (
	tracedJobMu    sync.Mutex
	tracedJobTrace trace.SpanContext
)

func (j *tracedJob) Handle() error { return nil }
func (j *tracedJob) HandleContext(ctx context.Context) error {
	tracedJobMu.Lock()
	defer tracedJobMu.Unlock()
	tracedJobTrace = trace.SpanContextFromContext(ctx)
	return nil
}

// A traced request's queries, outgoing calls and dispatched jobs are its
// children, and a caller's traceparent is continued.
func TestWithTracingFollowsARequestThroughItsWork(t *testing.T) {
	provider, recorder := recordingProvider(t)

	var sentTraceparent string
	upstream := httptest.NewServer(nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		sentTraceparent = r.Header.Get("Traceparent")
		w.WriteHeader(204)
	}))
	defer upstream.Close()

	jobs := queue.NewMemoryQueue()
	queue.RegisterJobType(&tracedJob{})

	app := Configure(t.TempDir()).
		WithTracing(func(contracts.Application) (trace.TracerProvider, error) { return provider, nil }).
		WithRouting(func(routing *Routing) {
			routing.API(func(r *http.Router) {
				r.Get("/widgets/{widget}", func(ctx *http.Context) error {
					if _, err := database.Find[tracedWidget](ctx.Param("widget"), database.Context(ctx.Context())); err != nil {
						return err
					}
					if _, err := client.New().WithContext(ctx.Context()).Get(upstream.URL + "/ping?key=secret"); err != nil {
						return err
					}
					if err := queue.Dispatch(ctx.Context(), jobs, &tracedJob{}); err != nil {
						return err
					}
					return ctx.String("ok")
				})
			})
		}).
		Create()
	kernel := kernelFor(t, app)

	manager := database.NewManager(database.Config{
		Default:     "test",
		Connections: map[string]database.ConnectionConfig{"test": {Driver: "sqlite", Database: ":memory:"}},
	})
	previous := database.Default()
	database.SetDefault(manager)
	t.Cleanup(func() {
		database.SetDefault(previous)
		manager.Close()
	})
	_, err := manager.Statement(`CREATE TABLE traced_widgets (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT, created_at TIMESTAMP, updated_at TIMESTAMP)`)
	require.NoError(t, err)
	require.NoError(t, database.Create(&tracedWidget{Name: "gear"}))

	callerTrace := "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01"
	reply := request(t, kernel, "GET", "/api/widgets/1", nil, "Traceparent", callerTrace)
	require.Equal(t, 200, reply.status, reply.body)

	// The worker runs the job later, with the provider queue:work gets.
	worker := queue.NewWorker(jobs)
	worker.TracerProvider = container.MustResolve[trace.TracerProvider](app)
	require.NoError(t, worker.Drain())

	spans := recorder.Ended()
	server := spanNamed(t, spans, "GET /api/widgets/:widget")
	assert.Equal(t, "0af7651916cd43dd8448eb211c80319c", server.SpanContext().TraceID().String(), "the caller's trace continues")
	assert.Equal(t, "b7ad6b7169203331", server.Parent().SpanID().String())

	query := spanNamed(t, spans, "SELECT")
	assert.Equal(t, server.SpanContext().SpanID(), query.Parent().SpanID())
	for _, attr := range query.Attributes() {
		assert.NotEqual(t, "db.query.parameters", string(attr.Key), "bindings stay out of the trace")
	}

	outgoing := spanNamed(t, spans, "GET")
	assert.Equal(t, server.SpanContext().SpanID(), outgoing.Parent().SpanID())
	assert.Contains(t, sentTraceparent, outgoing.SpanContext().SpanID().String(), "the upstream joins the trace")
	for _, attr := range outgoing.Attributes() {
		assert.NotContains(t, attr.Value.String(), "secret", "the query string stays out of the trace")
	}

	job := spanNamed(t, spans, "queue.process github.com/genesysflow/go-genesys.tracedJob")
	assert.Equal(t, server.SpanContext().TraceID(), job.SpanContext().TraceID())
	assert.Equal(t, server.SpanContext().SpanID(), job.Parent().SpanID(), "the job is a child of the request that dispatched it")
	tracedJobMu.Lock()
	assert.Equal(t, job.SpanContext().SpanID(), tracedJobTrace.SpanID(), "the job runs in its span")
	tracedJobMu.Unlock()
}

// Console commands get a span of their own; a command that runs until
// it is stopped does not.
func TestWithTracingSpansConsoleCommands(t *testing.T) {
	provider, recorder := recordingProvider(t)
	var inSpan bool
	app := Configure(t.TempDir()).
		WithTracing(func(contracts.Application) (trace.TracerProvider, error) { return provider, nil }).
		WithCobra(func(app contracts.Application, root *cobra.Command) {
			root.AddCommand(&cobra.Command{
				Use: "report",
				RunE: func(cmd *cobra.Command, args []string) error {
					inSpan = trace.SpanContextFromContext(cmd.Context()).IsValid()
					return nil
				},
			})
		}).
		Create()
	require.NoError(t, app.Boot())
	t.Cleanup(func() { _ = app.Terminate() })

	kernel := container.MustResolve[*console.Kernel](app)
	require.NoError(t, kernel.Handle([]string{"report"}))
	assert.True(t, inSpan, "the command reads its span from cmd.Context()")
	spanNamed(t, recorder.Ended(), "console report")
}

// Without WithTracing nothing is traced and the request runs as before.
func TestWithoutTracingNothingIsRecorded(t *testing.T) {
	app := Configure(t.TempDir()).
		WithRouting(func(routing *Routing) {
			routing.Web(func(r *http.Router) {
				r.Get("/", func(ctx *http.Context) error {
					if trace.SpanContextFromContext(ctx.Context()).IsValid() {
						return ctx.String("traced")
					}
					return ctx.String("plain")
				})
			})
		}).
		Create()
	kernel := kernelFor(t, app)
	assert.Equal(t, "plain", request(t, kernel, "GET", "/", nil).body)
	_, err := container.Resolve[trace.TracerProvider](app)
	assert.Error(t, err)
}

// Work after the response is a span of its own in the request's trace,
// with children of its own, though the request's span has ended - and an
// application terminating waits for it before its spans are flushed.
func TestWithTracingFollowsBackgroundWork(t *testing.T) {
	provider, recorder := recordingProvider(t)
	started, release := make(chan struct{}), make(chan struct{})
	app := Configure(t.TempDir()).
		WithTracing(func(contracts.Application) (trace.TracerProvider, error) { return provider, nil }).
		WithRouting(func(routing *Routing) {
			routing.Web(func(r *http.Router) {
				r.Get("/receipts", func(ctx *http.Context) error {
					ctx.Background(func(ctx context.Context) error {
						close(started)
						<-release
						_, span := telemetry.Start(ctx, "send receipt", trace.SpanKindClient)
						span.End()
						return nil
					})
					return ctx.String("ok")
				})
			})
		}).
		Create()
	kernel := kernelFor(t, app)
	require.Equal(t, 200, request(t, kernel, "GET", "/receipts", nil).status)
	<-started

	terminated := make(chan struct{})
	go func() {
		_ = app.Terminate()
		close(terminated)
	}()
	time.Sleep(50 * time.Millisecond) // terminating, and waiting for the work
	close(release)
	<-terminated

	spans := recorder.Ended()
	server := spanNamed(t, spans, "GET /receipts")
	background := spanNamed(t, spans, "http.background")
	assert.Equal(t, server.SpanContext().SpanID(), background.Parent().SpanID())
	assert.True(t, background.EndTime().After(server.EndTime()), "it ran after the response")
	send := spanNamed(t, spans, "send receipt")
	assert.Equal(t, background.SpanContext().SpanID(), send.Parent().SpanID())
}

// A chain dispatched under a request's context carries its trace to the
// worker, link after link.
func TestWithTracingFollowsAChain(t *testing.T) {
	provider, recorder := recordingProvider(t)
	jobs := queue.NewMemoryQueue()
	queue.RegisterJobType(&tracedJob{})
	app := Configure(t.TempDir()).
		WithTracing(func(contracts.Application) (trace.TracerProvider, error) { return provider, nil }).
		WithRouting(func(routing *Routing) {
			routing.Web(func(r *http.Router) {
				r.Get("/podcasts", func(ctx *http.Context) error {
					if err := queue.Chain(jobs, queue.WithContext(ctx.Context(), &tracedJob{}), &tracedJob{}); err != nil {
						return err
					}
					return ctx.String("ok")
				})
			})
		}).
		Create()
	kernel := kernelFor(t, app)
	require.Equal(t, 200, request(t, kernel, "GET", "/podcasts", nil).status)

	worker := queue.NewWorker(jobs)
	worker.TracerProvider = provider
	require.NoError(t, worker.Drain())

	spans := recorder.Ended()
	server := spanNamed(t, spans, "GET /podcasts")
	var links []sdktrace.ReadOnlySpan
	for _, span := range spans {
		if span.Name() == "queue.process genesys.chain" {
			links = append(links, span)
		}
	}
	require.Len(t, links, 2)
	assert.Equal(t, server.SpanContext().SpanID(), links[0].Parent().SpanID(), "the chain is a child of the request")
	assert.Equal(t, links[0].SpanContext().SpanID(), links[1].Parent().SpanID(), "and each link of the one before")
	tracedJobMu.Lock()
	assert.Equal(t, server.SpanContext().TraceID(), tracedJobTrace.TraceID())
	tracedJobMu.Unlock()
}

type consoleKey struct{}

// A context the caller gave the root command reaches a traced command.
func TestWithTracingKeepsTheConsoleContext(t *testing.T) {
	provider, _ := recordingProvider(t)
	var seen any
	app := Configure(t.TempDir()).
		WithTracing(func(contracts.Application) (trace.TracerProvider, error) { return provider, nil }).
		WithCobra(func(app contracts.Application, root *cobra.Command) {
			root.AddCommand(&cobra.Command{
				Use: "report",
				RunE: func(cmd *cobra.Command, args []string) error {
					seen = cmd.Context().Value(consoleKey{})
					return nil
				},
			})
		}).
		Create()
	require.NoError(t, app.Boot())
	t.Cleanup(func() { _ = app.Terminate() })

	kernel := container.MustResolve[*console.Kernel](app)
	kernel.RootCommand().SetContext(context.WithValue(context.Background(), consoleKey{}, "caller"))
	require.NoError(t, kernel.Handle([]string{"report"}))
	assert.Equal(t, "caller", seen)
}

// A kernel handling a command twice traces each run in a span of its own.
func TestWithTracingSpansEachRunOfACommand(t *testing.T) {
	provider, recorder := recordingProvider(t)
	var seen []trace.SpanID
	app := Configure(t.TempDir()).
		WithTracing(func(contracts.Application) (trace.TracerProvider, error) { return provider, nil }).
		WithCobra(func(app contracts.Application, root *cobra.Command) {
			root.AddCommand(&cobra.Command{
				Use: "report",
				RunE: func(cmd *cobra.Command, args []string) error {
					seen = append(seen, trace.SpanContextFromContext(cmd.Context()).SpanID())
					return nil
				},
			})
		}).
		Create()
	require.NoError(t, app.Boot())
	t.Cleanup(func() { _ = app.Terminate() })

	kernel := container.MustResolve[*console.Kernel](app)
	require.NoError(t, kernel.Handle([]string{"report"}))
	require.NoError(t, kernel.Handle([]string{"report"}))

	var runs []trace.SpanID
	for _, span := range recorder.Ended() {
		if span.Name() == "console report" {
			runs = append(runs, span.SpanContext().SpanID())
		}
	}
	assert.Equal(t, runs, seen, "each run sees its own span")
	for _, span := range recorder.Ended() {
		if span.Name() == "console report" {
			assert.False(t, span.Parent().IsValid(), "each run is a trace of its own, not a child of the run before")
		}
	}
}

// A context the caller gave the command itself is kept, ahead of the
// root's.
func TestWithTracingKeepsASubcommandsContext(t *testing.T) {
	provider, _ := recordingProvider(t)
	var seen any
	report := &cobra.Command{
		Use: "report",
		RunE: func(cmd *cobra.Command, args []string) error {
			seen = cmd.Context().Value(consoleKey{})
			return nil
		},
	}
	app := Configure(t.TempDir()).
		WithTracing(func(contracts.Application) (trace.TracerProvider, error) { return provider, nil }).
		WithCobra(func(app contracts.Application, root *cobra.Command) { root.AddCommand(report) }).
		Create()
	require.NoError(t, app.Boot())
	t.Cleanup(func() { _ = app.Terminate() })

	report.SetContext(context.WithValue(context.Background(), consoleKey{}, "subcommand"))
	require.NoError(t, container.MustResolve[*console.Kernel](app).Handle([]string{"report"}))
	assert.Equal(t, "subcommand", seen)
}

// shutdownRecorder is a provider that notes the deadline it was shut
// down within.
type shutdownRecorder struct {
	noop.TracerProvider
	deadline time.Time
}

// Shutdown notes the first call: the container calls it again as it
// shuts down.
func (p *shutdownRecorder) Shutdown(ctx context.Context) error {
	if p.deadline.IsZero() {
		p.deadline, _ = ctx.Deadline()
	}
	return nil
}

// Flushing traces at termination stays within the termination's deadline.
func TestWithTracingFlushesWithinTheShutdownDeadline(t *testing.T) {
	provider := &shutdownRecorder{}
	app := Configure(t.TempDir()).
		WithTracing(func(contracts.Application) (trace.TracerProvider, error) { return provider, nil }).
		Create()
	require.NoError(t, app.Boot())

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	_ = app.TerminateWithContext(ctx)
	require.False(t, provider.deadline.IsZero(), "shut down")
	assert.False(t, provider.deadline.After(deadline), "not given more time than the shutdown had")
}
