package middleware

import (
	"sync/atomic"

	"github.com/genesysflow/go-genesys/contracts"
)

// resolved caches a value resolved from the application serving the
// request. It is held per middleware instance, never per package: a test
// process boots many applications, and each must see its own.
type resolved[T any] struct {
	entry atomic.Pointer[resolvedEntry[T]]
}

type resolvedEntry[T any] struct {
	app   contracts.Application
	value T
}

func (r *resolved[T]) get(app contracts.Application, resolve func(contracts.Application) (T, error)) (T, error) {
	if entry := r.entry.Load(); entry != nil && entry.app == app {
		return entry.value, nil
	}
	value, err := resolve(app)
	if err != nil {
		var zero T
		return zero, err
	}
	r.entry.Store(&resolvedEntry[T]{app: app, value: value})
	return value, nil
}
