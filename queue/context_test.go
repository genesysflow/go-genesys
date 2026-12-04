package queue_test

import (
	"context"
	"sync"
	"testing"

	"github.com/genesysflow/go-genesys/queue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type requestKey struct{}

// contextJob records the request value its context carries.
type contextJob struct {
	Label string `json:"label"`
}

var (
	contextSeenMu sync.Mutex
	contextSeen   []string
)

func (j *contextJob) Handle() error { return j.HandleContext(context.Background()) }

func (j *contextJob) HandleContext(ctx context.Context) error {
	value, _ := ctx.Value(requestKey{}).(string)
	contextSeenMu.Lock()
	defer contextSeenMu.Unlock()
	contextSeen = append(contextSeen, j.Label+":"+value)
	if ctx.Err() != nil {
		contextSeen = append(contextSeen, j.Label+":cancelled")
	}
	return nil
}

func takeContextSeen() []string {
	contextSeenMu.Lock()
	defer contextSeenMu.Unlock()
	seen := contextSeen
	contextSeen = nil
	return seen
}

func init() { queue.RegisterJobType(&contextJob{}) }

func TestDispatchRunsSyncJobsUnderTheContext(t *testing.T) {
	takeContextSeen()
	ctx := context.WithValue(context.Background(), requestKey{}, "req-1")

	require.NoError(t, queue.Dispatch(ctx, queue.NewSyncQueue(), &contextJob{Label: "single"}))
	require.NoError(t, queue.Chain(queue.NewSyncQueue(),
		queue.WithContext(ctx, &contextJob{Label: "first"}), &contextJob{Label: "second"}))

	assert.Equal(t, []string{"single:req-1", "first:req-1", "second:req-1"}, takeContextSeen(),
		"a chain whose first link was given a context runs every link under it")

	require.NoError(t, queue.NewBatch().Dispatch(queue.NewSyncQueue(),
		queue.WithContext(ctx, &contextJob{Label: "member"}), &contextJob{Label: "plain"}))
	assert.Equal(t, []string{"member:req-1", "plain:"}, takeContextSeen(),
		"a batch member runs under the context it was given")
}

// A dispatched job is stored as itself: the payload a worker pops is the
// job, not the wrapper, and a fake records the job.
func TestDispatchStoresTheJobItself(t *testing.T) {
	takeContextSeen()
	ctx := context.WithValue(context.Background(), requestKey{}, "req-2")

	fake := queue.NewFake()
	require.NoError(t, queue.Dispatch(ctx, fake, &contextJob{Label: "faked"}))
	pushed := queue.AssertPushed[contextJob](t, fake)
	require.Len(t, pushed, 1)
	assert.Equal(t, "faked", pushed[0].Label)

	memory := queue.NewMemoryQueue()
	require.NoError(t, queue.Dispatch(ctx, memory, &contextJob{Label: "stored"}))
	worker := queue.NewWorker(memory)
	require.NoError(t, worker.Drain())
	assert.Equal(t, []string{"stored:"}, takeContextSeen())
}

// The worker runs a job under its own context's values, and stopping the
// worker does not cancel the job in flight.
func TestWorkerRunsJobsUnderItsContextWithoutCancellingThem(t *testing.T) {
	takeContextSeen()
	memory := queue.NewMemoryQueue()
	require.NoError(t, memory.Push(&contextJob{Label: "worked"}))

	ctx, cancel := context.WithCancel(context.WithValue(context.Background(), requestKey{}, "worker"))
	cancel()
	processed, err := queue.NewWorker(memory).RunOnceContext(ctx)
	require.NoError(t, err)
	assert.True(t, processed)
	assert.Equal(t, []string{"worked:worker"}, takeContextSeen())
}
