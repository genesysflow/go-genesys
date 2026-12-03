// Package otlp builds the tracer provider an application exports its
// traces with, over OTLP/HTTP, from the standard OpenTelemetry variables:
//
//	genesys.Configure().WithTracing(otlp.FromEnv)
//
// with, in .env:
//
//	OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:4318
//	OTEL_SERVICE_NAME=blog   # defaults to app.name
//
// Tracing stays off while no endpoint is set, so the same build runs with
// and without a collector. The exporter reads the rest of the
// OTEL_EXPORTER_OTLP_* variables - headers, timeout, compression - and the
// SDK reads OTEL_TRACES_SAMPLER and OTEL_RESOURCE_ATTRIBUTES.
package otlp

import (
	"context"
	"os"
	"strings"

	"github.com/genesysflow/go-genesys/contracts"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

// FromEnv returns a provider exporting to the OTLP endpoint the
// environment names, or nil - tracing off - when it names none or sets
// OTEL_SDK_DISABLED=true. The provider batches spans; the application
// flushes them when it terminates.
func FromEnv(app contracts.Application) (trace.TracerProvider, error) {
	if !Enabled() {
		return nil, nil
	}

	ctx := context.Background()
	exporter, err := otlptracehttp.New(ctx)
	if err != nil {
		return nil, err
	}

	// The application's name first, so OTEL_SERVICE_NAME - read from the
	// environment after it - overrides it.
	service := "genesys"
	if app != nil {
		if name := app.GetConfig().GetString("app.name"); name != "" {
			service = name
		}
	}
	res, err := resource.New(ctx,
		resource.WithTelemetrySDK(),
		resource.WithAttributes(attribute.String("service.name", service)),
		resource.WithFromEnv(),
	)
	if err != nil {
		return nil, err
	}

	return sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exporter),
		sdktrace.WithResource(res),
	), nil
}

// Enabled reports whether the environment turns tracing on: it names an
// OTLP endpoint and does not disable the SDK.
func Enabled() bool {
	if strings.EqualFold(strings.TrimSpace(os.Getenv("OTEL_SDK_DISABLED")), "true") {
		return false
	}
	return os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") != "" || os.Getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT") != ""
}
