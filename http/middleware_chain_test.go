package http_test

import (
	"strings"
	"sync"
	"testing"

	genhttp "github.com/genesysflow/go-genesys/http"
	"github.com/stretchr/testify/assert"
)

// trace returns middleware that appends its name to the request's trace,
// so a handler can report the order the chain actually ran in.
func trace(name string) genhttp.MiddlewareFunc {
	return func(ctx *genhttp.Context, next func() error) error {
		previous, _ := ctx.Get("trace").(string)
		ctx.Set("trace", previous+name+",")
		return next()
	}
}

func traced(ctx *genhttp.Context) error {
	got, _ := ctx.Get("trace").(string)
	return ctx.String(strings.TrimSuffix(got, ","))
}

// Kernel middleware runs first, then each enclosing group from the
// outside in, then the route's own - including what was chained onto the
// route after it was registered.
func TestMiddlewareChainOrder(t *testing.T) {
	k := bootKernel(t)
	k.Use(trace("kernel"))
	k.Group("/a", func(a *genhttp.Router) {
		a.Group("/b", func(b *genhttp.Router) {
			b.GET("/c", traced, trace("route")).Middleware(trace("chained"))
		}, trace("inner"))
	}, trace("outer"))

	genhttp.NewTestCase(t, k).Get("/a/b/c").AssertOK().
		AssertSee("kernel,outer,inner,route,chained")
}

// Middleware added after a route is registered still applies to it -
// on the router, on a group, and on the route itself - and so does
// middleware added after the route has already served requests.
func TestMiddlewareAddedLateStillApplies(t *testing.T) {
	k := bootKernel(t)
	var group *genhttp.Router
	var route *genhttp.Route
	k.Group("/g", func(g *genhttp.Router) {
		group = g
		route = g.GET("/r", traced)
	})

	tc := genhttp.NewTestCase(t, k)
	tc.Get("/g/r").AssertOK().AssertSee("")

	k.Use(trace("kernel"))
	tc.Get("/g/r").AssertOK().AssertSee("kernel")

	group.Use(trace("group"))
	tc.Get("/g/r").AssertOK().AssertSee("kernel,group")

	route.Middleware(trace("route"))
	tc.Get("/g/r").AssertOK().AssertSee("kernel,group,route")
}

// Two routes given the same middleware slice each own their stack:
// chaining onto one must not leak into the other, even when the shared
// slice has spare capacity for append to write into.
func TestRouteMiddlewareDoesNotAliasASharedStack(t *testing.T) {
	k := bootKernel(t)
	stack := make([]genhttp.MiddlewareFunc, 1, 8)
	stack[0] = trace("shared")

	k.GET("/one", traced, stack...).Middleware(trace("one"))
	k.GET("/two", traced, stack...).Middleware(trace("two"))

	tc := genhttp.NewTestCase(t, k)
	tc.Get("/one").AssertOK().AssertSee("shared,one").AssertDontSee("two")
	tc.Get("/two").AssertOK().AssertSee("shared,two").AssertDontSee("one")
}

// The same for groups: Use on one group must not reach a sibling group
// that was created from the same slice.
func TestGroupMiddlewareDoesNotAliasASharedStack(t *testing.T) {
	k := bootKernel(t)
	stack := make([]genhttp.MiddlewareFunc, 1, 8)
	stack[0] = trace("shared")

	k.Group("/one", func(g *genhttp.Router) {
		g.Use(trace("one"))
		g.GET("/", traced)
	}, stack...)
	k.Group("/two", func(g *genhttp.Router) {
		g.Use(trace("two"))
		g.GET("/", traced)
	}, stack...)

	tc := genhttp.NewTestCase(t, k)
	tc.Get("/one/").AssertOK().AssertSee("shared,one").AssertDontSee("two")
	tc.Get("/two/").AssertOK().AssertSee("shared,two").AssertDontSee("one")
}

// Middleware that answers without calling next ends the chain there.
func TestMiddlewareShortCircuits(t *testing.T) {
	k := bootKernel(t)
	reached := false
	k.GET("/", func(ctx *genhttp.Context) error {
		reached = true
		return ctx.String("handler")
	}, func(ctx *genhttp.Context, next func() error) error {
		return ctx.Forbidden()
	})

	genhttp.NewTestCase(t, k).Get("/").AssertStatus(403)
	assert.False(t, reached)
}

// A fallback runs the router's middleware too.
func TestFallbackRunsRouterMiddleware(t *testing.T) {
	k := bootKernel(t)
	k.Use(trace("kernel"))
	k.Router().Fallback(traced, trace("fallback"))

	genhttp.NewTestCase(t, k).Get("/nowhere").AssertOK().AssertSee("kernel,fallback")
}

// The context store may be used from goroutines a handler starts.
func TestContextStoreIsSafeForConcurrentUse(t *testing.T) {
	k := bootKernel(t)
	k.GET("/", func(ctx *genhttp.Context) error {
		var wg sync.WaitGroup
		for i := range 8 {
			wg.Go(func() {
				key := string(rune('a' + i))
				ctx.Set(key, i)
				_ = ctx.Get(key)
				ctx.Request().Set(key, i)
				_ = ctx.Request().Get(key)
			})
		}
		wg.Wait()
		return ctx.String("ok")
	})

	genhttp.NewTestCase(t, k).Get("/").AssertOK()
}

// The matched route is available to handlers and middleware alike, and
// an unset key reads back as nil.
func TestContextRouteAndMissingKeys(t *testing.T) {
	k := bootKernel(t)
	k.GET("/named", func(ctx *genhttp.Context) error {
		if ctx.Get("absent") != nil || ctx.Request().Get("absent") != nil {
			return ctx.String("unexpected value")
		}
		return ctx.String(ctx.RouteName())
	}, func(ctx *genhttp.Context, next func() error) error {
		if ctx.Route() == nil {
			return ctx.String("no route in middleware")
		}
		return next()
	}).Name("the.route")

	genhttp.NewTestCase(t, k).Get("/named").AssertOK().AssertSee("the.route")
}
