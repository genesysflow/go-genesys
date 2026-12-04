package http

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/genesysflow/go-genesys/contracts"
	"github.com/genesysflow/go-genesys/task"
	"github.com/genesysflow/go-genesys/telemetry"
	"go.opentelemetry.io/otel/trace"
)

// Background runs fn once the handler has returned, without holding up
// the response - a receipt to send, a cache to warm. It may start before
// the client has received the response:
//
//	ctx.Background(func(ctx context.Context) error {
//	    return mailer.Send(ctx, receipt)
//	})
//
// fn receives a context of its own, carrying the request's values but not
// its deadline or cancellation; never the *Context, which Fiber reuses
// for the next request. With tracing on, the work is a span of its own in
// the request's trace, and its queries and calls are that span's
// children. An error or a panic is logged. Terminating the application
// waits up to BackgroundGrace for work still running.
//
// For work that must not be lost when the process stops, dispatch a job.
func (c *Context) Background(fn func(ctx context.Context) error) {
	// The span starts now, while the request's span still records: the
	// request's has ended by the time fn runs, and a span cannot start
	// under an ended one.
	base, span := telemetry.Start(context.WithoutCancel(c.Context()), "http.background", trace.SpanKindInternal)
	c.background = append(c.background, func() {
		err := task.Safely(base, fn)
		telemetry.End(span, err)
		if err != nil {
			reportBackground(c.app, err)
		}
	})
}

// BackgroundGrace is how long terminating the application waits for
// background work still running.
var BackgroundGrace = 30 * time.Second

// backgroundWork tracks one application's running background work.
type backgroundWork struct{ wg sync.WaitGroup }

var backgrounds sync.Map // contracts.Application -> *backgroundWork

// startBackground starts a request's background work. The functions are
// closures over the request's values, not its Context, so they are safe
// to run once the Context has gone back to Fiber's pool.
func startBackground(app contracts.Application, work []func()) {
	var tracker *backgroundWork
	if app != nil {
		created := &backgroundWork{}
		actual, loaded := backgrounds.LoadOrStore(app, created)
		tracker = actual.(*backgroundWork)
		if !loaded {
			if withContext, ok := app.(interface {
				TerminatingContext(func(context.Context, contracts.Application))
			}); ok {
				withContext.TerminatingContext(WaitForBackground)
			} else {
				app.Terminating(func(app contracts.Application) { WaitForBackground(context.Background(), app) })
			}
		}
		tracker.wg.Add(len(work))
	}
	for _, fn := range work {
		go func() {
			if tracker != nil {
				defer tracker.wg.Done()
			}
			fn()
		}()
	}
}

// WaitForBackground waits for the background work app's requests started
// (see Context.Background), up to BackgroundGrace or until ctx is done.
// A graceful shutdown calls it once the server has stopped taking
// requests, and terminating the application does; something that must
// run after that work - a tracer flushing its spans - calls it first. It
// waits once: a later call returns at once.
func WaitForBackground(ctx context.Context, app contracts.Application) {
	actual, ok := backgrounds.LoadAndDelete(app)
	if !ok {
		return
	}
	done := make(chan struct{})
	go func() {
		actual.(*backgroundWork).wg.Wait()
		close(done)
	}()
	grace := time.NewTimer(BackgroundGrace)
	defer grace.Stop()
	select {
	case <-done:
	case <-grace.C:
		reportBackground(app, fmt.Errorf("http: background work still running after %s", BackgroundGrace))
	case <-ctx.Done():
		reportBackground(app, fmt.Errorf("http: background work still running at shutdown: %w", ctx.Err()))
	}
}

func reportBackground(app contracts.Application, err error) {
	if app == nil || app.GetLogger() == nil {
		return
	}
	app.GetLogger().Error("Background work failed", "error", err.Error())
}
