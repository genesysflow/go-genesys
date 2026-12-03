package task_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/genesysflow/go-genesys/task"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRunWaitsForEveryTask(t *testing.T) {
	var done atomic.Int32
	err := task.Run(context.Background(),
		func(context.Context) error { done.Add(1); return nil },
		func(context.Context) error { done.Add(1); return nil },
	)
	require.NoError(t, err)
	assert.Equal(t, int32(2), done.Load())
}

// The first failure is returned, and the others see their context end.
func TestRunCancelsTheRestOnTheFirstFailure(t *testing.T) {
	failure := errors.New("lookup failed")
	var sawCancel atomic.Bool
	err := task.Run(context.Background(),
		func(context.Context) error { return failure },
		func(ctx context.Context) error {
			select {
			case <-ctx.Done():
				sawCancel.Store(true)
				return ctx.Err()
			case <-time.After(5 * time.Second):
				return nil
			}
		},
	)
	assert.ErrorIs(t, err, failure)
	assert.True(t, sawCancel.Load())
}

func TestRunRecoversAPanic(t *testing.T) {
	err := task.Run(context.Background(), func(context.Context) error { panic("boom") })
	var panicked *task.PanicError
	require.ErrorAs(t, err, &panicked)
	assert.Equal(t, "boom", panicked.Value)
	assert.NotEmpty(t, panicked.Stack)
}

func TestRunStopsWithItsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := task.Run(ctx, func(ctx context.Context) error { <-ctx.Done(); return nil })
	assert.ErrorIs(t, err, context.Canceled)
}

// When ctx is cancelled first, its cause is the answer, though a task
// then fails with an error of its own.
func TestRunReportsTheCancellationThatCameFirst(t *testing.T) {
	stopped := errors.New("shutting down")
	ctx, cancel := context.WithCancelCause(context.Background())

	err := task.Run(ctx, func(ctx context.Context) error {
		cancel(stopped)
		<-ctx.Done()
		return errors.New("interrupted")
	})
	assert.ErrorIs(t, err, stopped)
}
