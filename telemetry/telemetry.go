// Package telemetry traces the framework's work with OpenTelemetry: each
// request, the queries and outgoing HTTP calls it makes, the jobs it
// dispatches and the console commands that run.
//
// Tracing is off until the application is given a tracer provider - with
// genesys.Configure().WithTracing(otlp.FromEnv) the provider is built
// from the standard OTEL_EXPORTER_OTLP_* variables - and costs nothing
// while it is off. A request's span reaches the code it calls through the
// standard context: pass ctx.Context() to the ORM, the HTTP client and
// the queue, and their spans join the request's trace.
//
// The package depends on the OpenTelemetry API alone; the SDK and the
// OTLP exporter live in telemetry/otlp, which only an application that
// turns tracing on imports.
package telemetry

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

// Untraced is the annotation that keeps a console command out of tracing:
// one that runs until it is stopped - serve, queue:work - would otherwise
// get a span lasting its whole life. The requests and jobs it handles are
// traced instead.
//
//	cmd.Annotations = map[string]string{telemetry.Untraced: "true"}
const Untraced = "genesys.untraced"

// InstrumentationName names the framework's tracer.
const InstrumentationName = "github.com/genesysflow/go-genesys"

// propagator reads and writes W3C trace context - the traceparent and
// tracestate headers - without touching OpenTelemetry's global state.
var propagator = propagation.TraceContext{}

// Start begins a span that is a child of the span ctx carries, using that
// span's provider. When ctx carries no recording span, it returns ctx and
// a span that does nothing, without allocating: framework code calls it
// on every query, traced or not.
func Start(ctx context.Context, name string, kind trace.SpanKind, attrs ...attribute.KeyValue) (context.Context, trace.Span) {
	if ctx == nil {
		return ctx, noop
	}
	parent := trace.SpanFromContext(ctx)
	if !parent.IsRecording() {
		return ctx, noop
	}
	return parent.TracerProvider().Tracer(InstrumentationName).Start(ctx, name,
		trace.WithSpanKind(kind), trace.WithAttributes(attrs...))
}

// StartRoot begins a span with provider: a child of the span context ctx
// carries - a remote one read with Extract, say - or the root of a new
// trace. A nil provider starts nothing.
func StartRoot(ctx context.Context, provider trace.TracerProvider, name string, kind trace.SpanKind, attrs ...attribute.KeyValue) (context.Context, trace.Span) {
	if provider == nil {
		return ctx, noop
	}
	return provider.Tracer(InstrumentationName).Start(ctx, name,
		trace.WithSpanKind(kind), trace.WithAttributes(attrs...))
}

// Recording reports whether ctx carries a span being recorded - whether
// work done under ctx would be traced.
func Recording(ctx context.Context) bool {
	return ctx != nil && trace.SpanFromContext(ctx).IsRecording()
}

// End ends a span, marking it failed when err is not nil.
func End(span trace.Span, err error) {
	if !span.IsRecording() {
		return
	}
	if err != nil {
		err = Redact(err)
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	}
	span.End()
}

// Redact is err as a span may record it. net/http's *url.Error - wrapped
// however deep - names the whole URL; the span gets it without the query
// string, credentials or fragment. The caller keeps the original.
func Redact(err error) error {
	var urlErr *url.Error
	if !errors.As(err, &urlErr) {
		return err
	}
	redacted := "(url)"
	if parsed, parseErr := url.Parse(urlErr.URL); parseErr == nil {
		parsed.User, parsed.RawQuery, parsed.ForceQuery, parsed.Fragment, parsed.RawFragment = nil, "", false, "", ""
		redacted = parsed.String()
	}
	if redacted == urlErr.URL {
		return err
	}
	message := err.Error()
	message = strings.ReplaceAll(message, strconv.Quote(urlErr.URL), strconv.Quote(redacted))
	message = strings.ReplaceAll(message, urlErr.URL, redacted)
	return redactedError{message: message}
}

// redactedError is an error's message with its URL redacted.
type redactedError struct{ message string }

func (e redactedError) Error() string { return e.message }

// Inject writes ctx's trace context into carrier - outgoing headers, a
// job's payload - so the work on the other side joins the trace.
func Inject(ctx context.Context, carrier propagation.TextMapCarrier) {
	if ctx == nil || !trace.SpanContextFromContext(ctx).IsValid() {
		return
	}
	propagator.Inject(ctx, carrier)
}

// Extract reads a trace context Inject wrote into carrier, returning ctx
// with it as the remote parent of the spans started under it.
func Extract(ctx context.Context, carrier propagation.TextMapCarrier) context.Context {
	return propagator.Extract(ctx, carrier)
}

// noop is the span returned when nothing is traced.
var noop = trace.SpanFromContext(context.Background())
