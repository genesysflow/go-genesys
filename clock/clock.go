// Package clock is the time the framework reads when time means
// something to the application - a model's created_at, a cache entry's
// expiry, a signed URL's deadline, when a delayed job becomes due - so a
// test can stop it and move it:
//
//	func TestTrialExpires(t *testing.T) {
//	    now := clock.Freeze(t)           // time stands still
//	    user := startTrial(t)
//	    now.Travel(15 * 24 * time.Hour)  // two weeks pass, instantly
//	    assert.True(t, user.TrialExpired())
//	}
//
// Application code reads clock.Now() where it would read time.Now() for
// the same reasons. Durations measured for their own sake - how long a
// query took - keep the real clock, as do timers that actually wait.
//
// A frozen clock is process-wide, like Laravel's: a test that freezes it
// must not run in parallel with tests that read it. Redis and the
// database keep their own time; the drivers here compare times they
// computed in Go, so delayed jobs, cache entries and sessions follow a
// frozen clock, but a TTL Redis enforces itself does not.
package clock

import (
	"sync"
	"sync/atomic"
	"time"
)

// TB is the part of testing.TB Freeze needs.
type TB interface {
	Helper()
	Cleanup(func())
}

// frozen is the clock in place of the real one, or nil.
var frozen atomic.Pointer[Frozen]

// Now returns the current time: the real one, or the frozen clock's.
func Now() time.Time {
	if f := frozen.Load(); f != nil {
		return f.Now()
	}
	return time.Now()
}

// Since is Now().Sub(t).
func Since(t time.Time) time.Duration { return Now().Sub(t) }

// Until is t.Sub(Now()).
func Until(t time.Time) time.Duration { return t.Sub(Now()) }

// Frozen is a clock that only moves when it is told to.
type Frozen struct {
	mu  sync.Mutex
	now time.Time
}

// Freeze stops the clock at at - the current time when none is given -
// until the test ends.
func Freeze(t TB, at ...time.Time) *Frozen {
	t.Helper()
	start := time.Now()
	if len(at) > 0 {
		start = at[0]
	}
	f := &Frozen{now: start}
	previous := frozen.Swap(f)
	t.Cleanup(func() { frozen.Store(previous) })
	return f
}

// Now is the frozen time.
func (f *Frozen) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

// Travel moves the clock forward by d - back, for a negative d.
func (f *Frozen) Travel(d time.Duration) *Frozen {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
	return f
}

// TravelTo sets the clock to t.
func (f *Frozen) TravelTo(t time.Time) *Frozen {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = t
	return f
}
