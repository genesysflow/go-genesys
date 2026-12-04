package queue

import (
	"context"
	"time"

	"github.com/genesysflow/go-genesys/telemetry"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// SyncQueue is a synchronous queue driver.
// It executes jobs immediately in the dispatching goroutine.
type SyncQueue struct{}

// NewSyncQueue creates a new synchronous queue.
func NewSyncQueue() *SyncQueue {
	return &SyncQueue{}
}

// Push executes the job immediately - under the context it was
// dispatched with, when it was (see Dispatch). Inline runs settle in one
// shot, so batch wrappers report their outcome right away.
func (q *SyncQueue) Push(job Job) error {
	job, ctx := unwrap(job)
	if ctx == nil {
		ctx = context.Background()
	}
	span := trace.SpanFromContext(context.Background())
	if telemetry.Recording(ctx) {
		ctx, span = telemetry.Start(ctx, "queue.process "+nameForJob(job), trace.SpanKindInternal,
			attribute.String("messaging.system", "genesys"),
			attribute.String("messaging.operation.type", "process"),
		)
	}
	err := handle(ctx, job)
	telemetry.End(span, err)
	notifySettled(job, err, false)
	return err
}

// Later executes the job immediately; the sync driver ignores delays,
// matching Laravel's sync connection.
func (q *SyncQueue) Later(_ time.Duration, job Job) error {
	return q.Push(job)
}

// PushOn runs the job immediately - the sync driver has no named
// queues, matching Laravel's sync connection where onQueue is a no-op.
func (q *SyncQueue) PushOn(queueName string, delay time.Duration, job Job) error {
	return q.Push(job)
}
