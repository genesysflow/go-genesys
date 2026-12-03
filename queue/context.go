package queue

import (
	"context"
	"encoding/json"
	"time"
)

// Dispatch pushes a job under ctx: the sync driver runs it with ctx, and
// the other drivers carry ctx's trace with the payload, so the job's
// span joins the request that dispatched it.
//
//	err := queue.Dispatch(ctx.Context(), q, &jobs.PublishPost{PostID: post.ID})
func Dispatch(ctx context.Context, q Queue, job Job) error {
	return q.Push(WithContext(ctx, job))
}

// DispatchLater is Dispatch after a delay.
func DispatchLater(ctx context.Context, q Queue, delay time.Duration, job Job) error {
	return q.Later(delay, WithContext(ctx, job))
}

// WithContext attaches ctx to a job for any push - Push, Later, PushOn,
// LaterOn, Chain, a batch. The job is stored exactly as before; only the
// trace travels with it.
func WithContext(ctx context.Context, job Job) Job {
	if ctx == nil || job == nil {
		return job
	}
	if dispatched, ok := job.(*dispatchedJob); ok {
		job = dispatched.job
	}
	return &dispatchedJob{job: job, ctx: ctx}
}

// dispatchedJob is a job on its way onto a queue, with the context it was
// dispatched under.
type dispatchedJob struct {
	job Job
	ctx context.Context
}

func (d *dispatchedJob) Handle() error { return handle(d.ctx, d.job) }

func (d *dispatchedJob) HandleContext(ctx context.Context) error { return handle(ctx, d.job) }

// MarshalJSON stores the job itself, for a driver outside this package
// that serializes what it is given.
func (d *dispatchedJob) MarshalJSON() ([]byte, error) { return json.Marshal(d.job) }

// unwrap returns the job a dispatch wrapped, and the context it carried.
func unwrap(job Job) (Job, context.Context) {
	if dispatched, ok := job.(*dispatchedJob); ok {
		return dispatched.job, dispatched.ctx
	}
	return job, nil
}

// handle runs a job under ctx: HandleContext for a context-aware job,
// Handle for any other.
func handle(ctx context.Context, job Job) error {
	if aware, ok := job.(ContextJob); ok {
		if ctx == nil {
			ctx = context.Background()
		}
		return aware.HandleContext(ctx)
	}
	return job.Handle()
}
