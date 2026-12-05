package queue

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/genesysflow/go-genesys/cache"
	"github.com/genesysflow/go-genesys/telemetry"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

// Worker processes jobs popped from a queue driver.
type Worker struct {
	driver Driver

	// Queue is the queue name to process (driver default when empty).
	Queue string

	// Queues, when set, is a priority-ordered list of queues: each poll
	// drains the first queue with a ready job before falling through to
	// the next - Laravel's queue:work --queue=high,default. Overrides
	// Queue.
	Queues []string

	// Sleep is how long to wait when the queue is empty (default 1s).
	Sleep time.Duration

	// Tries is the default max attempts per job (default 3); jobs can
	// override via the HasTries interface.
	Tries int

	// Backoff is the default delay before retrying a failed job
	// (default 5s); jobs can override via the HasBackoff interface.
	Backoff time.Duration

	// Timeout bounds each job's execution (0 = unlimited); jobs can
	// override via the HasTimeout interface. A timed-out job counts as
	// a failed attempt and follows the normal retry/fail path. Jobs
	// implementing ContextJob receive the deadline through their
	// context; plain Handle() jobs are abandoned to finish in the
	// background while the worker moves on.
	Timeout time.Duration

	// TracerProvider, when set, records a span for each job - a child of
	// the request that dispatched it, when that request was traced (see
	// Dispatch). genesys.Configure().WithTracing sets it for queue:work.
	TracerProvider trace.TracerProvider

	// OnError, when set, is called with processing errors (job failures
	// and infrastructure errors) so callers can log them. A job's own
	// failure - its error, or a payload or model that would not load - is
	// a *JobError.
	OnError func(err error)

	// OnJob, when set, is called once for every job the worker settles -
	// done, released for a retry, failed for good - after the driver has
	// been told. queue:work prints a line from it.
	OnJob func(result JobResult)

	// middleware wraps every job's execution (see Use).
	middleware []JobMiddleware

	// restart signalling (see WatchRestart).
	restartStore cache.Store
	startedAt    time.Time
}

// JobStatus is what became of a job the worker processed.
type JobStatus int

const (
	// JobDone: the job succeeded and was deleted.
	JobDone JobStatus = iota

	// JobRetrying: the attempt failed and the job was released for
	// another.
	JobRetrying

	// JobFailed: the job failed for good and was moved to the failed
	// jobs.
	JobFailed

	// JobDeferred: WithoutOverlapping found a sibling running, so the job
	// was put back without consuming an attempt.
	JobDeferred
)

// String renders the status the way queue:work prints it.
func (s JobStatus) String() string {
	switch s {
	case JobDone:
		return "DONE"
	case JobRetrying:
		return "RETRY"
	case JobFailed:
		return "FAIL"
	case JobDeferred:
		return "DEFERRED"
	}
	return fmt.Sprintf("JobStatus(%d)", int(s))
}

// JobResult describes one job the worker settled (see Worker.OnJob).
type JobResult struct {
	// Name is the job's registered name.
	Name string

	// Queue is the queue it was popped from.
	Queue string

	// Attempt is this attempt's number, from 1; Tries the most it gets.
	Attempt, Tries int

	Status JobStatus

	// Err is why the attempt failed, or was deferred.
	Err error

	// Duration is how long the attempt took, loading its models included.
	Duration time.Duration

	// RetryIn is the delay before a retried or deferred job is available
	// again.
	RetryIn time.Duration
}

// JobError is a job's own failure as the worker reports it to OnError:
// the job returned an error or panicked, or its payload or models would
// not load. Anything else OnError receives is the queue's own trouble.
type JobError struct {
	// Name is the job's registered name.
	Name string

	// Attempt is the failed attempt's number.
	Attempt int

	// Err is the underlying error.
	Err error

	message string
}

func (e *JobError) Error() string { return e.message }

func (e *JobError) Unwrap() error { return e.Err }

// jobError wraps err, reported as message.
func jobError(name string, attempt int, err error, message string) *JobError {
	return &JobError{Name: name, Attempt: attempt, Err: err, message: message}
}

// settle tells OnJob what became of a job.
func (w *Worker) settle(reserved *ReservedJob, tries int, status JobStatus, err error, started time.Time, retryIn time.Duration) {
	if w.OnJob == nil {
		return
	}
	w.OnJob(JobResult{
		Name:     reserved.Name,
		Queue:    reserved.Queue,
		Attempt:  reserved.Attempts,
		Tries:    tries,
		Status:   status,
		Err:      err,
		Duration: time.Since(started),
		RetryIn:  retryIn,
	})
}

// NewWorker creates a worker for the given driver.
func NewWorker(driver Driver) *Worker {
	return &Worker{
		driver:  driver,
		Sleep:   time.Second,
		Tries:   3,
		Backoff: 5 * time.Second,
	}
}

// Run processes jobs until the context is cancelled.
func (w *Worker) Run(ctx context.Context) error {
	if w.startedAt.IsZero() {
		w.startedAt = time.Now()
	}

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		// Checked between jobs, so a restart never interrupts work in
		// flight.
		if w.shouldRestart() {
			return ErrRestartRequested
		}

		processed, err := w.RunOnceContext(ctx)
		if err != nil {
			w.report(err)
		}
		if !processed {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(w.Sleep):
			}
		}
	}
}

// RunOnce pops and processes a single job. It returns whether a job was
// processed; job failures are handled (release or fail) and reported via
// OnError, not returned.
func (w *Worker) RunOnce() (bool, error) {
	return w.RunOnceContext(context.Background())
}

// RunOnceContext is RunOnce with the job run under ctx's values. The
// worker shutting down - ctx being cancelled - does not cancel the job
// in flight; its timeout, when it has one, does.
func (w *Worker) RunOnceContext(ctx context.Context) (bool, error) {
	reserved, err := w.pop()
	if err != nil {
		return false, err
	}
	if reserved == nil {
		return false, nil
	}

	started := time.Now()
	job, envelope, pending, err := decodeEnvelope(reserved.Payload)
	if err != nil {
		// Unresolvable payloads can never succeed: fail them immediately.
		if failErr := w.driver.Fail(reserved, err); failErr != nil {
			return true, failErr
		}
		w.report(jobError(reserved.Name, reserved.Attempts, err, err.Error()))
		w.settle(reserved, reserved.Attempts, JobFailed, err, started, 0)
		return true, nil
	}
	tries := w.triesFor(job)

	// Give queue-aware jobs (chains, batches) a handle back to the
	// driver so they can dispatch their continuation.
	if aware, ok := job.(QueueAware); ok {
		aware.SetQueue(w.driver)
	}

	jobCtx := context.WithoutCancel(ctx)
	if len(envelope.Trace) > 0 {
		jobCtx = telemetry.Extract(jobCtx, propagation.MapCarrier(envelope.Trace))
	}
	jobCtx, span := telemetry.StartRoot(jobCtx, w.TracerProvider, "queue.process "+envelope.Job, trace.SpanKindConsumer,
		attribute.String("messaging.system", "genesys"),
		attribute.String("messaging.operation.type", "process"),
		attribute.String("genesys.queue.job", envelope.Job),
		attribute.Int("messaging.delivery.attempt", reserved.Attempts),
	)

	if err := w.loadModels(jobCtx, envelope.Job, job, pending); err != nil {
		telemetry.End(span, err)
		w.report(jobError(reserved.Name, reserved.Attempts, err, err.Error()))
		if errors.Is(err, errLoadingModel) && reserved.Attempts < tries {
			// The payload is fine; the database was not. Try again later.
			backoff := w.backoffFor(job)
			if err := w.driver.Release(reserved, backoff); err != nil {
				return true, err
			}
			w.settle(reserved, tries, JobRetrying, err, started, backoff)
			return true, nil
		}
		// The model is gone, or will not load: no attempt can succeed.
		if failErr := w.driver.Fail(reserved, err); failErr != nil {
			return true, failErr
		}
		w.settle(reserved, tries, JobFailed, err, started, 0)
		return true, nil
	}

	jobErr := w.runJob(jobCtx, job)
	telemetry.End(span, jobErr)

	if jobErr != nil {
		if errors.Is(jobErr, ErrOverlapping) {
			// Blocked by a running sibling, not failed: put it back
			// without consuming an attempt. OnJob still hears this
			// attempt's own number.
			attempted := *reserved
			reserved.Attempts--
			notifySettled(job, jobErr, true)
			backoff := w.backoffFor(job)
			if err := w.driver.Release(reserved, backoff); err != nil {
				return true, err
			}
			w.settle(&attempted, tries, JobDeferred, jobErr, started, backoff)
			return true, nil
		}
		w.report(jobError(reserved.Name, reserved.Attempts, jobErr,
			fmt.Sprintf("queue: job %s failed (attempt %d): %v", reserved.Name, reserved.Attempts, jobErr)))
		// A chain link or batch member whose model was deleted: no
		// attempt can succeed.
		if reserved.Attempts >= tries || errors.Is(jobErr, errModelMissing) {
			notifySettled(job, jobErr, false)
			if err := w.driver.Fail(reserved, jobErr); err != nil {
				return true, err
			}
			w.settle(reserved, tries, JobFailed, jobErr, started, 0)
			return true, nil
		}
		notifySettled(job, jobErr, true)
		backoff := w.backoffFor(job)
		if err := w.driver.Release(reserved, backoff); err != nil {
			return true, err
		}
		w.settle(reserved, tries, JobRetrying, jobErr, started, backoff)
		return true, nil
	}

	notifySettled(job, nil, false)
	if err := w.driver.Delete(reserved); err != nil {
		return true, err
	}
	w.settle(reserved, tries, JobDone, nil, started, 0)
	return true, nil
}

// settlementAware jobs (batch wrappers) learn the final outcome of a
// run once the worker has decided it; willRetry marks a release for
// another attempt rather than a terminal result.
type settlementAware interface {
	settled(finalErr error, willRetry bool)
}

func notifySettled(job Job, err error, willRetry bool) {
	if aware, ok := job.(settlementAware); ok {
		aware.settled(err, willRetry)
	}
}

// pop reserves the next job, honouring the priority list when set.
func (w *Worker) pop() (*ReservedJob, error) {
	if len(w.Queues) == 0 {
		return w.driver.Pop(w.Queue)
	}
	for _, queueName := range w.Queues {
		reserved, err := w.driver.Pop(queueName)
		if err != nil || reserved != nil {
			return reserved, err
		}
	}
	return nil, nil
}

// Drain processes jobs until the queue is empty; useful in tests and for
// one-shot processing (queue:work --once drains a single job instead).
func (w *Worker) Drain() error {
	for {
		processed, err := w.RunOnce()
		if err != nil {
			return err
		}
		if !processed {
			return nil
		}
	}
}

func (w *Worker) triesFor(job Job) int {
	if withTries, ok := job.(HasTries); ok {
		if tries := withTries.Tries(); tries > 0 {
			return tries
		}
	}
	if w.Tries > 0 {
		return w.Tries
	}
	return 1
}

func (w *Worker) backoffFor(job Job) time.Duration {
	if withBackoff, ok := job.(HasBackoff); ok {
		return withBackoff.Backoff()
	}
	return w.Backoff
}

func (w *Worker) timeoutFor(job Job) time.Duration {
	if withTimeout, ok := job.(HasTimeout); ok {
		if timeout := withTimeout.Timeout(); timeout > 0 {
			return timeout
		}
	}
	return w.Timeout
}

// loadModels loads the models a job holds by key, within the job's
// timeout - a budget of its own, before the one its handler gets.
func (w *Worker) loadModels(ctx context.Context, name string, job Job, pending []pendingModel) error {
	if len(pending) == 0 {
		return nil
	}
	if timeout := w.timeoutFor(job); timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	return loadJobModels(ctx, name, job, pending)
}

func (w *Worker) report(err error) {
	if w.OnError != nil {
		w.OnError(err)
	}
}

// ErrTimeout marks a job attempt that exceeded its timeout; it counts
// as a normal failure for retry accounting.
var ErrTimeout = fmt.Errorf("queue: job timed out")

// runWithTimeout runs a job with an optional deadline. Context-aware
// jobs get the deadline through their context; plain jobs are run in a
// goroutine and abandoned when the deadline passes (Go cannot kill a
// goroutine), so long-running plain jobs should implement ContextJob.
func runWithTimeout(ctx context.Context, job Job, timeout time.Duration) error {
	if timeout <= 0 {
		if aware, ok := job.(ContextJob); ok {
			return safeHandleContext(aware, ctx)
		}
		return safeHandle(job)
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		if aware, ok := job.(ContextJob); ok {
			done <- safeHandleContext(aware, ctx)
			return
		}
		done <- safeHandle(job)
	}()

	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return fmt.Errorf("%w after %s", ErrTimeout, timeout)
	}
}

// safeHandle runs a job, converting panics into errors so a panicking job
// cannot kill the worker.
func safeHandle(job Job) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	return job.Handle()
}

// safeHandleContext is safeHandle for context-aware jobs.
func safeHandleContext(job ContextJob, ctx context.Context) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	return job.HandleContext(ctx)
}
