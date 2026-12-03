package http_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/genesysflow/go-genesys/foundation"
	genhttp "github.com/genesysflow/go-genesys/http"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type requestValue struct{}

// Background work runs after the handler returns, with the request's
// values but not its cancellation, and terminating the application waits
// for it.
func TestBackgroundRunsAfterTheHandler(t *testing.T) {
	app := foundation.New()
	require.NoError(t, app.Boot())
	k := genhttp.NewKernel(app, genhttp.KernelConfig{DisableStartupMessage: true})

	var (
		mu       sync.Mutex
		events   []string
		release  = make(chan struct{})
		finished = make(chan struct{})
	)
	note := func(event string) {
		mu.Lock()
		defer mu.Unlock()
		events = append(events, event)
	}

	k.GET("/order", func(ctx *genhttp.Context) error {
		ctx.FiberCtx().SetContext(context.WithValue(ctx.Context(), requestValue{}, "order-7"))
		ctx.Background(func(bg context.Context) error {
			<-release
			note("background:" + bg.Value(requestValue{}).(string))
			if bg.Err() != nil {
				note("cancelled")
			}
			close(finished)
			return nil
		})
		ctx.Background(func(context.Context) error { panic("recovered, not fatal") })
		ctx.Background(func(context.Context) error { return errors.New("logged") })
		note("handler")
		return ctx.String("placed")
	})

	resp, err := k.Fiber().Test(httptest.NewRequest("GET", "/order", nil), fiber.TestConfig{Timeout: 0})
	require.NoError(t, err)
	assert.Equal(t, 200, resp.StatusCode, "the response does not wait for the work")

	close(release)
	terminated := make(chan struct{})
	go func() {
		_ = app.Terminate()
		close(terminated)
	}()
	select {
	case <-terminated:
	case <-time.After(5 * time.Second):
		t.Fatal("Terminate did not return")
	}
	select {
	case <-finished:
	default:
		t.Fatal("Terminate returned before the background work finished")
	}

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []string{"handler", "background:order-7"}, events)
}

// A shutdown's deadline bounds the wait for background work.
func TestWaitForBackgroundStopsAtTheDeadline(t *testing.T) {
	app := foundation.New()
	require.NoError(t, app.Boot())
	k := genhttp.NewKernel(app, genhttp.KernelConfig{DisableStartupMessage: true})
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	k.GET("/slow", func(ctx *genhttp.Context) error {
		ctx.Background(func(context.Context) error { <-release; return nil })
		return ctx.String("ok")
	})
	_, err := k.Fiber().Test(httptest.NewRequest("GET", "/slow", nil), fiber.TestConfig{Timeout: 0})
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	start := time.Now()
	genhttp.WaitForBackground(ctx, app)
	assert.Less(t, time.Since(start), 5*time.Second, "not the 30s grace")

	start = time.Now()
	genhttp.WaitForBackground(context.Background(), app)
	assert.Less(t, time.Since(start), time.Second, "a second wait returns at once")
}

// Terminating with a deadline bounds the wait for background work, with
// no server shutdown in front of it.
func TestTerminateWithContextBoundsTheBackgroundWait(t *testing.T) {
	app := foundation.New()
	require.NoError(t, app.Boot())
	k := genhttp.NewKernel(app, genhttp.KernelConfig{DisableStartupMessage: true})
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	k.GET("/slow", func(ctx *genhttp.Context) error {
		ctx.Background(func(context.Context) error { <-release; return nil })
		return ctx.String("ok")
	})
	_, err := k.Fiber().Test(httptest.NewRequest("GET", "/slow", nil), fiber.TestConfig{Timeout: 0})
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	start := time.Now()
	_ = app.TerminateWithContext(ctx)
	assert.Less(t, time.Since(start), 5*time.Second, "not the 30s grace")
}
