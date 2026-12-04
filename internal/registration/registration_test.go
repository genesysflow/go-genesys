package registration

import (
	"errors"
	"testing"

	"github.com/genesysflow/go-genesys/contracts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func failing(msg string) Check {
	return func(contracts.Application) error { return errors.New(msg) }
}

func TestDeferOutsideAScopeDoesNothing(t *testing.T) {
	assert.False(t, Defer(failing("never")))
}

func TestCollectGathersWhatItsGoroutineDefers(t *testing.T) {
	var fromOther bool
	checks := Collect(func() {
		require.True(t, Defer(failing("one")))
		done := make(chan struct{})
		go func() { fromOther = Defer(failing("elsewhere")); close(done) }()
		<-done
		inner := Collect(func() { Defer(failing("inner")) })
		assert.Len(t, inner, 1)
		Defer(failing("two"))
	})
	assert.False(t, fromOther, "another goroutine has no scope of its own")
	require.Len(t, checks, 2)
	assert.EqualError(t, Run(nil, checks), "one\ntwo")
}

func TestAPanicClosesTheScope(t *testing.T) {
	assert.Panics(t, func() { Collect(func() { panic("route file") }) })
	assert.False(t, Defer(failing("after")))
}
