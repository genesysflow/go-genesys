package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/genesysflow/go-genesys/telemetry"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// startQuery begins a span for a statement run under ctx, when ctx is
// being traced. The span records the statement, never its bindings: they
// hold the values - emails, tokens - a trace must not carry. The query
// builder binds every value, so its statements carry none; a literal
// written into raw SQL is part of the statement, and is recorded.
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

// endQuery ends a statement's span. A failure is recorded by its type
// alone: a driver's message can quote the row's values - MySQL's
// "Duplicate entry 'ada@example.com' for key 'email'". A cancelled or
// timed-out statement says so.
func endQuery(span trace.Span, err error) {
	if !span.IsRecording() {
		return
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		description := "query failed"
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			description = context.DeadlineExceeded.Error()
		case errors.Is(err, context.Canceled):
			description = context.Canceled.Error()
		}
		span.SetAttributes(attribute.String("error.type", fmt.Sprintf("%T", err)))
		span.SetStatus(codes.Error, description)
	}
	span.End()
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
