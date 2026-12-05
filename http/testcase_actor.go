package http

import (
	"crypto/rand"
	"encoding/hex"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/gofiber/fiber/v3"
)

// testActorHeader carries a test case's identity from TestCase.Do to the
// kernel. Its value is a random nonce the kernel looks up among the test
// cases registered on it, so a request from anywhere else - which cannot
// know a nonce, and reaches a kernel with none registered - is never
// authenticated by it. The header is removed before anything else reads
// the request.
const testActorHeader = "X-Genesys-Test-Actor"

// actingAsKey is the Fiber locals key holding the user a test case acts
// as. The type is unexported, so only this package can set it: neither a
// request nor application code can make a guard believe in a test user.
type actingAsKey struct{}

// testActor is who a test case acts as: a user, and the abilities of the
// token it holds - nil for every ability.
type testActor struct {
	user      any
	abilities []string
}

// testActors is a kernel's registry of the test cases acting as a user.
type testActors struct {
	active atomic.Bool
	mu     sync.RWMutex
	cases  map[string]*TestCase

	// injectorInstalled is set once the router middleware that puts the
	// acting user on the context is in place.
	injectorInstalled atomic.Bool
}

// register records a test case and returns the nonce its requests carry.
func (a *testActors) register(tc *TestCase) string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		panic("http test: no randomness for the acting-as nonce: " + err.Error())
	}
	nonce := hex.EncodeToString(buf)

	a.mu.Lock()
	if a.cases == nil {
		a.cases = make(map[string]*TestCase)
	}
	a.cases[nonce] = tc
	a.mu.Unlock()
	a.active.Store(true)
	return nonce
}

// handler is the Fiber handler NewKernel installs first: it turns a
// registered test case's nonce into the acting-as marker.
func (a *testActors) handler(c fiber.Ctx) error {
	if !a.active.Load() {
		return c.Next()
	}
	nonce := c.Get(testActorHeader)
	if nonce == "" {
		return c.Next()
	}
	c.Request().Header.Del(testActorHeader)

	a.mu.RLock()
	tc := a.cases[nonce]
	a.mu.RUnlock()
	if tc == nil || tc.user == nil {
		return c.Next()
	}
	c.Locals(actingAsKey{}, &testActor{user: tc.user, abilities: slices.Clone(tc.abilities)})
	return c.Next()
}

// ActingUser reports the user a test case's ActingAs authenticates this
// request as. Guards consult it before the session or the token, which is
// what lets ActingAs get past auth middleware; nothing outside a test
// case can set it.
//
// abilities are those of the token the user is acting with: nil means
// every ability (ActingAs), anything else exactly those (ActingAsToken).
func ActingUser(ctx *Context) (user any, abilities []string, ok bool) {
	if ctx == nil || ctx.FiberCtx() == nil {
		return nil, nil, false
	}
	actor, _ := ctx.FiberCtx().Locals(actingAsKey{}).(*testActor)
	if actor == nil {
		return nil, nil, false
	}
	return actor.user, slices.Clone(actor.abilities), true
}
