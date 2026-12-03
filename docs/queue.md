# Queues

## Defining jobs

A job is a struct whose exported fields are serialized into the payload:

```go
type SendEmailJob struct {
    Email   string `json:"email"`
    Message string `json:"message"`
}

func (j *SendEmailJob) Handle() error {
    return sendEmail(j.Email, j.Message)
}

// Optional overrides
func (j *SendEmailJob) Tries() int              { return 5 }
func (j *SendEmailJob) Backoff() time.Duration  { return 30 * time.Second }
func (j *SendEmailJob) JobName() string         { return "emails.send" }
```

Every job type must be registered before workers can deserialize it —
do it in an init or provider:

```go
queue.Register[SendEmailJob]()
```

With `genesys.Configure`, list the jobs instead - no `JobName` needed,
the type is the name:

```go
genesys.Configure().WithJobs(&jobs.SendEmailJob{}, &jobs.WeeklyDigest{})
```

`queue.RegisterJobType(&SendEmailJob{})` is the same outside the
builder. Keep a `JobName` when payloads already on a queue must survive
the type being renamed or moved.

## Dispatching

```go
import queuefacade "github.com/genesysflow/go-genesys/facades/queue"

queuefacade.Dispatch(&SendEmailJob{Email: "user@example.com"})
queuefacade.DispatchLater(10*time.Minute, &SendEmailJob{Email: "user@example.com"})
```

Dispatch with the request's context to keep the trace: with tracing
on, the job's span is a child of the request that dispatched it, even
when a worker runs it later. A job that implements
`HandleContext(ctx context.Context) error` gets that context (the
dispatch context on the sync driver, the worker's otherwise) in place of
`Handle`:

```go
queue.Dispatch(ctx.Context(), q, &SendEmailJob{Email: user.Email})
queue.DispatchLater(ctx.Context(), q, time.Hour, &SendReminder{UserID: user.ID})
```

### Models in jobs

Tag a model field `queue:"model"` and the payload stores only its
primary key; the worker loads the model again before the job runs, like
Laravel's `SerializesModels`:

```go
type PublishPost struct {
    Post *models.Post `json:"post" queue:"model"`
}
```

The job sees the model as it is when it runs, and no column ends up in
the queue. A model deleted in the meantime fails the job at once,
without retries, in a chain or a batch too; a database error while
loading it is retried like any other failure. Loading runs within the
job's `Timeout`, a budget of its own before the one `Handle` gets.
Dispatching an unsaved model is an error, and a tag on a field that is
not a named pointer to a model - an embedded one included, whose columns
would be flattened into the payload - panics when the job is
registered.

A chain whose first link, or a batch member, is given a context with
`queue.WithContext(ctx, job)` runs under it, and its trace continues
from link to link.

## Connections

```yaml
# config/queue.yaml
default: database
connections:
  sync:      {driver: sync}      # runs jobs inline (development/tests)
  memory:    {driver: memory}    # in-process, lost on restart
  database:
    driver: database
    table: jobs
    failed_table: failed_jobs
    queue: default
```

The database driver needs its tables — create them in a migration:

```go
func (m *CreateQueueTables) Up(builder *schema.Builder) error {
    return queue.CreateJobsTables(builder)
}
```

## Workers

```bash
go run . queue:work                       # process until Ctrl+C
go run . queue:work --tries=5 --sleep=2s
go run . queue:work --once                # single job
go run . queue:work --stop-when-empty     # drain then exit
```

Workers reserve jobs with a conditional update, so multiple workers can run
concurrently without double-processing. Panicking jobs are caught, retried
up to their tries, then moved to the failed table.

## Failed jobs

```bash
go run . queue:failed          # list
go run . queue:retry 42        # retry one
go run . queue:retry all       # retry everything
```

## Redis Driver

```yaml
# config/queue.yaml
default: redis
connections:
  redis:
    driver: redis
    addr: ${REDIS_ADDR:-localhost:6379}
    prefix: "queues:"
```

Jobs live on a Redis list per queue; delayed and released jobs wait in a
sorted set until due. Failed jobs land on a Redis list with the same
`queue:failed` / `queue:retry` commands.

## Chains

`queue.Chain` runs jobs strictly one after another; a failing link stops
the rest:

```go
queue.Chain(q,
    &ProcessPodcast{ID: id},
    &OptimizePodcast{ID: id},
    &ReleasePodcast{ID: id},
)
```

## Batches

Batches track a group of jobs with completion callbacks:

```go
batch := queue.NewBatch().
    Then(func(b *queue.Batch) { log.Info("all imports done") }).
    Catch(func(b *queue.Batch, err error) { log.Error("import failed", "err", err) }).
    Finally(func(b *queue.Batch) { cleanup() })

batch.Dispatch(q, jobs...)

done, total := batch.Progress()
```

Progress lives in-process: callbacks fire when the batch's jobs are
worked in the same process (any driver); workers in other processes
still run the jobs.

## Maintenance Mode

```bash
go run . down --message "Upgrading" --retry 300 --secret letmein
go run . up
```

With `middleware.Maintenance` registered, every request gets a 503 (and
`Retry-After`) while the down file exists; `?secret=...` bypasses via a
cookie for operators. `genesys.Configure` registers it in the default
global middleware stack with `Path: filepath.Join(app.BasePath(),
middleware.DefaultDownFilePath)`, so it reads exactly where `go run .
down` writes; `MaintenanceConfig.Path`
overrides that location (match it with `down --file`).

## Job Middleware

Middleware wraps job execution on the worker; jobs may also declare
their own via a `Middleware()` method:

```go
worker.Use(func(job queue.Job, next func() error) error {
    started := time.Now()
    defer func() { log.Info("job done", "took", time.Since(started)) }()
    return next()
})
```

`WithoutOverlapping` serialises jobs sharing an `OverlapKey()` through a
cache lock, and `DispatchUnique` drops duplicate dispatches within a
window (`UniqueID()` or a payload hash):

```go
worker.Use(queue.WithoutOverlapping(store, time.Minute))
pushed, _ := queue.DispatchUnique(q, store, &RebuildIndex{}, time.Minute)
```

## Cross-Process Batches

With a batch repository installed, batch counters persist to a
`job_batches` table and are visible from any process:

```go
queue.SetBatchRepository(queue.NewDatabaseBatchRepository(conn.Driver(), conn, ""))

batch := queue.NewBatch().Then(func(b *queue.Batch) { ... })
batch.Dispatch(q, jobs...)

// anywhere, any process:
progress, _ := queue.FindBatch(batch.ID) // Total/Completed/Failed/Finished()
```

Completion callbacks still fire in the process that registered them.

## Named Queues & Priorities

Dispatch onto named queues and drain them in priority order:

```go
queue.PushOn(q, "high", &SendAlert{})
queue.LaterOn(q, "reports", time.Hour, &BuildReport{})
```

```bash
go run . queue:work --queue=high,default   # high drains first
```

Programmatically, set `worker.Queues = []string{"high", "default"}`.
The memory, database, and redis drivers all support named queues; the
sync driver runs everything inline.

## Monitoring and restarts

```
go run . queue:monitor high,default --max 100
go run . queue:restart
```

`queue:monitor` reports how many jobs are waiting per queue and flags
anything above `--max`. A driver that cannot count (the sync driver has
no backlog) says so rather than reporting an empty queue - which would
read as the opposite of the truth.

`queue:restart` leaves a timestamp in the cache. Workers that watch for
it stop once they finish the job in hand, and their supervisor starts
them again - which is how a deploy gets new code onto the queue without
killing a job mid-flight:

```go
worker := queue.NewWorker(driver)
worker.WatchRestart(cacheStore)

if err := worker.Run(ctx); errors.Is(err, queue.ErrRestartRequested) {
    // exit; the supervisor starts a fresh worker
}
```

A worker only honours a signal issued after it started, so the signal
from an earlier deploy does not stop the worker that replaced it.

Laravel's `queue:listen`, which runs a subprocess per job so code
changes are picked up, has no analogue here: this is a compiled binary,
and `queue:restart` covers the deploy case.
