package queue

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type neverRegisteredJob struct{}

func (j *neverRegisteredJob) Handle() error { return nil }

// A builder application registers jobs with WithJobs, so that is what the
// worker's error for an unregistered job tells it to do.
func TestUnregisteredJobErrorPointsAtWithJobs(t *testing.T) {
	q := NewMemoryQueue()
	require.NoError(t, q.Push(&neverRegisteredJob{}))

	var reported []error
	worker := NewWorker(q)
	worker.OnError = func(err error) { reported = append(reported, err) }
	_, err := worker.RunOnce()
	require.NoError(t, err)

	require.Len(t, reported, 1)
	assert.Contains(t, reported[0].Error(), "WithJobs(...)")
}
