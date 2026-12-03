package database

import (
	"context"
	"strings"

	"github.com/genesysflow/go-genesys/telemetry"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// startQuery begins a span for a statement run under ctx, when ctx is
// being traced. The span records the statement, never its bindings: they
// hold the values - emails, tokens - a trace must not carry.
func startQuery(ctx context.Context, connection, driver, statement string) (context.Context, trace.Span) {
	if !telemetry.Recording(ctx) {
		return telemetry.Start(ctx, "", trace.SpanKindClient)
	}
	operation := operationOf(statement)
	return telemetry.Start(ctx, operation, trace.SpanKindClient,
		attribute.String("db.system.name", systemName(driver)),
		attribute.String("db.operation.name", operation),
		attribute.String("db.query.text", statement),
		attribute.String("genesys.db.connection", connection),
	)
}

// operationOf is a statement's first keyword - SELECT, INSERT, WITH.
func operationOf(statement string) string {
	statement = strings.TrimSpace(statement)
	if end := strings.IndexAny(statement, " \t\n\r("); end > 0 {
		statement = statement[:end]
	}
	if statement == "" {
		return "QUERY"
	}
	return strings.ToUpper(statement)
}

// systemName is a driver's name as OpenTelemetry's db.system.name has it.
func systemName(driver string) string {
	switch driver {
	case "postgres", "pgx":
		return "postgresql"
	case "sqlite", "sqlite3":
		return "sqlite"
	default:
		return driver
	}
}
