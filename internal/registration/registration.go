// Package registration lets what a route file builds be checked against
// the application whose routes it registers, before any request runs.
//
// A middleware constructor such as auth.Authenticated(auth.Options{Guard:
// "web"}) is handed no application: it is a plain function call inside a
// route file. When that route file runs inside Collect - the route
// provider runs every route file that way - the constructor can Defer a
// check of what it names, and the provider runs the checks against the
// application once the routes are in, failing the boot instead of every
// request.
//
// A scope belongs to the goroutine that opened it, so applications booted
// side by side - parallel tests - never see each other's checks.
package registration

import (
	"bytes"
	"errors"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"

	"github.com/genesysflow/go-genesys/contracts"
)

// Check is a deferred check of something a route file named.
type Check func(app contracts.Application) error

type scope struct {
	checks []Check
}

var (
	mu     sync.Mutex
	scopes = map[uint64]*scope{}
	open   atomic.Int32 // how many scopes are open, so Defer is free when none is
)

// Collect runs fn with a scope open on the calling goroutine and returns
// the checks deferred within it. The scope closes when fn returns or
// panics; a scope already open on the goroutine is restored after it.
func Collect(fn func()) []Check {
	id := goroutineID()
	current := &scope{}

	mu.Lock()
	previous := scopes[id]
	scopes[id] = current
	mu.Unlock()
	open.Add(1)

	defer func() {
		mu.Lock()
		if previous != nil {
			scopes[id] = previous
		} else {
			delete(scopes, id)
		}
		mu.Unlock()
		open.Add(-1)
	}()

	fn()
	return current.checks
}

// Defer adds check to the scope open on the calling goroutine, reporting
// whether one was open. Outside a scope it does nothing, and the caller
// is left to check on first use as it always did.
func Defer(check Check) bool {
	if open.Load() == 0 {
		return false
	}
	id := goroutineID()
	mu.Lock()
	defer mu.Unlock()
	current := scopes[id]
	if current == nil {
		return false
	}
	current.checks = append(current.checks, check)
	return true
}

// Run runs checks against app and joins what they report.
func Run(app contracts.Application, checks []Check) error {
	var problems []error
	for _, check := range checks {
		if err := check(app); err != nil {
			problems = append(problems, err)
		}
	}
	return errors.Join(problems...)
}

// goroutineID is the calling goroutine's id, read from the header of its
// stack trace ("goroutine 18 [running]:"). It is only read while a route
// file registers, never per request.
func goroutineID() uint64 {
	var buf [64]byte
	n := runtime.Stack(buf[:], false)
	field := bytes.TrimPrefix(buf[:n], []byte("goroutine "))
	if i := bytes.IndexByte(field, ' '); i > 0 {
		field = field[:i]
	}
	id, _ := strconv.ParseUint(string(field), 10, 64)
	return id
}
