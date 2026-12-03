package client

import (
	"context"
	"errors"
	"fmt"
	nethttp "net/http"
	"net/url"

	"github.com/genesysflow/go-genesys/telemetry"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// startRequest begins a span for one attempt at a request, when ctx is
// traced. It names the host and path but not the query string, which may
// carry a key or a token.
func startRequest(ctx context.Context, req *nethttp.Request) (context.Context, trace.Span) {
	if !telemetry.Recording(ctx) {
		return ctx, trace.SpanFromContext(context.Background())
	}
	return telemetry.Start(ctx, req.Method, trace.SpanKindClient,
		attribute.String("http.request.method", req.Method),
		attribute.String("server.address", req.URL.Hostname()),
		attribute.String("url.path", req.URL.Path),
	)
}

// endRequest ends an attempt's span with the status it was answered with.
func endRequest(span trace.Span, status int, err error) {
	if !span.IsRecording() {
		return
	}
	span.SetAttributes(attribute.Int("http.response.status_code", status))
	if err == nil && status >= 500 {
		span.SetStatus(codes.Error, fmt.Sprintf("HTTP %d", status))
	}
	telemetry.End(span, traceError(err))
}

// traceError is err as a span may record it. net/http's *url.Error names
// the whole URL; the span gets it without the query string, credentials
// or fragment. The caller still gets the original.
func traceError(err error) error {
	var urlErr *url.Error
	if !errors.As(err, &urlErr) {
		return err
	}
	redacted := "(url)"
	if parsed, parseErr := url.Parse(urlErr.URL); parseErr == nil {
		parsed.User, parsed.RawQuery, parsed.ForceQuery, parsed.Fragment, parsed.RawFragment = nil, "", false, "", ""
		redacted = parsed.String()
	}
	return &url.Error{Op: urlErr.Op, URL: redacted, Err: urlErr.Err}
}
