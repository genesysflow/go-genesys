// Package task runs work concurrently without the usual hazards: a panic
// in one goroutine comes back as an error instead of killing the process,
// and the first failure cancels the rest.
//
//	var posts []models.Post
//	var count int64
//	err := task.Run(ctx.Context(),
//	    func(ctx context.Context) (err error) {
//	        posts, err = models.Posts.Query(database.Context(ctx)).Latest().Limit(10).Get()
//	        return err
//	    },
//	    func(ctx context.Context) (err error) {
//	        count, err = models.Posts.Query(database.Context(ctx)).Count()
//	        return err
//	    },
//	)
//
// For work that should outlive the request - sending a receipt without
// holding up the response - see http.Context.Background.
package task

import (
	"context"
	"fmt"
	"runtime/debug"
	"sync"
)

// Run runs each fn in its own goroutine and waits for all of them. The
// first to fail cancels the context the others were given, and its error
// is returned; a panic is recovered and returned as a *PanicError. When
// ctx is cancelled first, its error is returned.
func Run(ctx context.Context, fns ...func(ctx context.Context) error) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	var wg sync.WaitGroup
	for _, fn := range fns {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := Safely(ctx, fn); err != nil {
				cancel(err) // only the first cancellation sets the cause
			}
		}()
	}
	wg.Wait()

	// The first failure, or ctx's own cancellation when that came first.
	return context.Cause(ctx)
}

// Safely runs fn, returning a panic as a *PanicError rather than letting
// it unwind the goroutine.
func Safely(ctx context.Context, fn func(ctx context.Context) error) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = &PanicError{Value: recovered, Stack: debug.Stack()}
		}
	}()
	return fn(ctx)
}

// PanicError is a panic recovered from a task.
type PanicError struct {
	Value any
	Stack []byte
}

func (e *PanicError) Error() string { return fmt.Sprintf("task: panic: %v", e.Value) }

// Unwrap returns the panic value when it was an error.
func (e *PanicError) Unwrap() error {
	err, _ := e.Value.(error)
	return err
}
