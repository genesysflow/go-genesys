package middleware

import (
	"fmt"
	"strings"

	generrors "github.com/genesysflow/go-genesys/errors"
	"github.com/genesysflow/go-genesys/http"
	"github.com/genesysflow/go-genesys/telemetry"
	"github.com/gofiber/fiber/v3"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// Trace records a span for every request with provider, named for the
// route that matched - "GET /posts/:post" - and puts it in the request's
// context, so the queries, HTTP calls and jobs the handler makes under
// ctx.Context() are its children. A request carrying a W3C traceparent
// header continues the caller's trace.
//
// Register it first, so the span covers the whole stack.
// genesys.Configure().WithTracing does. A nil provider traces nothing.
func Trace(provider trace.TracerProvider) http.MiddlewareFunc {
	if provider == nil {
		return func(ctx *http.Context, next func() error) error { return next() }
	}
	return func(ctx *http.Context, next func() error) error {
		fiberCtx := ctx.FiberCtx()
		previous := fiberCtx.Context()

		// The span outlives the request, and Fiber reuses the buffers
		// behind these strings for the next one: copy them.
		method := strings.Clone(ctx.Method())
		name, route := method, ""
		if matched := ctx.Route(); matched != nil {
			route = matched.GetPath()
			name = method + " " + route
		}
		attrs := []attribute.KeyValue{
			attribute.String("http.request.method", method),
			attribute.String("url.path", strings.Clone(ctx.Path())),
		}
		if route != "" {
			attrs = append(attrs, attribute.String("http.route", route))
		}

		parent := telemetry.Extract(previous, headerCarrier{fiberCtx})
		spanCtx, span := telemetry.StartRoot(parent, provider, name, trace.SpanKindServer, attrs...)
		fiberCtx.SetContext(spanCtx)
		defer fiberCtx.SetContext(previous)

		// A panic unwinding past here - with Recover registered outside
		// Trace - still ends the span, as a 500, and keeps unwinding.
		finished := false
		defer func() {
			if !finished {
				span.SetAttributes(attribute.Int("http.response.status_code", 500))
				span.SetStatus(codes.Error, "panic")
				span.End()
			}
		}()

		err := next()
		finished = true
		// A browser's validation failure becomes a redirect back to its
		// form; render it now, so the span records the status the client
		// gets rather than the 422 the error stands for.
		if handled, presentErr := http.PresentValidationFailure(ctx, err); handled {
			err = presentErr
		}

		// As for the request log: an error returned down the chain is
		// rendered after this returns, so its status is the one the error
		// stands for, not the response's default 200.
		status := fiberCtx.Response().StatusCode()
		if err != nil {
			status = generrors.StatusCode(err)
		}
		span.SetAttributes(attribute.Int("http.response.status_code", status))
		if status >= 500 {
			span.SetStatus(codes.Error, fmt.Sprintf("HTTP %d", status))
			if err != nil {
				span.RecordError(telemetry.Redact(err))
			}
		}
		span.End()
		return err
	}
}

// headerCarrier reads a request's headers for trace propagation.
type headerCarrier struct{ ctx fiber.Ctx }

func (c headerCarrier) Get(key string) string { return strings.Clone(c.ctx.Get(key)) }
func (c headerCarrier) Set(string, string)    {}
func (c headerCarrier) Keys() []string        { return nil }
