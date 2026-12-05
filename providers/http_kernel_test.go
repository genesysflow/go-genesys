package providers_test

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/genesysflow/go-genesys/container"
	facaderoute "github.com/genesysflow/go-genesys/facades/route"
	"github.com/genesysflow/go-genesys/foundation"
	genhttp "github.com/genesysflow/go-genesys/http"
	"github.com/genesysflow/go-genesys/providers"
	"github.com/genesysflow/go-genesys/view"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A route file that panics fails the kernel build with its message, even
// on an application that is already booted - which is how genesys.Run
// hands it to `serve` - and asking again does not hand back the kernel it
// left half-registered.
func TestHTTPKernelReportsARouteFileThatFails(t *testing.T) {
	app := foundation.New(t.TempDir())
	app.InstanceType(func(r *genhttp.Router) {
		r.GET("/first", func(ctx *genhttp.Context) error { return nil })
		panic(errors.New(`middleware alias "auht" is not defined`))
	})
	require.NoError(t, app.Boot())

	kernel, err := providers.HTTPKernel(app)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `middleware alias "auht" is not defined`)
	assert.Nil(t, kernel)

	again, err := providers.HTTPKernel(app)
	require.Error(t, err, "a second build must report the first one's failure")
	assert.Nil(t, again)
}

// Everything a route file and a handler reach for is bound by the time the
// routes run: *http.Kernel, the "router" and the route facade.
func TestHTTPKernelBindsWhatRouteFilesUse(t *testing.T) {
	app := foundation.New(t.TempDir())

	var fromRouteFile *genhttp.Kernel
	app.InstanceType(func(r *genhttp.Router) {
		fromRouteFile = container.MustResolve[*genhttp.Kernel](r.App())
		r.GET("/posts/:slug", func(ctx *genhttp.Context) error { return nil }).Name("posts.show")
	})

	kernel, err := providers.HTTPKernel(app)
	require.NoError(t, err)
	require.NotNil(t, kernel)

	assert.Same(t, kernel, fromRouteFile, "the kernel resolves inside a route file")
	assert.Same(t, kernel, container.MustResolve[*genhttp.Kernel](app))

	router, err := container.Resolve[*genhttp.Router](app, "router")
	require.NoError(t, err)
	assert.Same(t, kernel.Router(), router)

	link, err := facaderoute.URLFor("posts.show", map[string]any{"slug": "hello"})
	require.NoError(t, err)
	assert.Equal(t, "/posts/hello", link)

	again, err := providers.HTTPKernel(app)
	require.NoError(t, err)
	assert.Same(t, kernel, again)
}

// Middleware is a Go value: a route file applies it by referring to it,
// so a misspelling is a compile error rather than an unknown alias.
func TestHTTPKernelRunsMiddlewareGivenAsValues(t *testing.T) {
	app := foundation.New(t.TempDir())

	tagged := func(ctx *genhttp.Context, next func() error) error {
		ctx.FiberCtx().Set("X-Tagged", "yes")
		return next()
	}
	app.InstanceType(func(r *genhttp.Router) {
		r.Middleware(tagged).Group(func(group *genhttp.Router) {
			group.GET("/tagged", func(ctx *genhttp.Context) error { return ctx.String("ok") })
		})
	})

	kernel, err := providers.HTTPKernel(app)
	require.NoError(t, err)

	genhttp.NewTestCase(t, kernel).Get("/tagged").AssertOK().AssertHeader("X-Tagged", "yes")
}

// A template's {{route}} with no router bound is an error, not an empty
// href: the dead link it would print is the bug the helper exists to catch.
func TestRouteHelperFailsWithoutARouter(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "page.html"), []byte(`<a href="{{route "home"}}">home</a>`), 0o600))

	app := foundation.New()
	require.NoError(t, app.Register(&providers.ViewServiceProvider{Config: &view.Config{Path: root}}))
	require.NoError(t, app.Boot())

	_, err := container.MustResolve[*view.Manager](app).RenderString("page", nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no router is bound")
}

// Concurrent first calls build the kernel once and all see the same
// outcome; none is handed a kernel another caller is still building.
func TestHTTPKernelBuildsOnceUnderConcurrentCalls(t *testing.T) {
	app := foundation.New(t.TempDir())
	var builds atomic.Int32
	app.InstanceType(func(r *genhttp.Router) {
		builds.Add(1)
		r.GET("/first", func(ctx *genhttp.Context) error { return nil })
		panic(errors.New("route file failed"))
	})
	require.NoError(t, app.Boot())

	var wg sync.WaitGroup
	errs := make([]error, 8)
	kernels := make([]*genhttp.Kernel, 8)
	for i := range errs {
		wg.Go(func() { kernels[i], errs[i] = providers.HTTPKernel(app) })
	}
	wg.Wait()

	assert.Equal(t, int32(1), builds.Load())
	for i := range errs {
		assert.Error(t, errs[i], "caller %d", i)
		assert.Nil(t, kernels[i], "caller %d", i)
	}
}
