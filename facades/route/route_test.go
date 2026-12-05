package route_test

import (
	"testing"

	"github.com/genesysflow/go-genesys/facades/route"
	"github.com/genesysflow/go-genesys/foundation"
	genhttp "github.com/genesysflow/go-genesys/http"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFacadeURLGeneration(t *testing.T) {
	app := foundation.New()
	require.NoError(t, app.Boot())
	kernel := genhttp.NewKernel(app, genhttp.KernelConfig{DisableStartupMessage: true})
	kernel.GET("/users/:id", func(ctx *genhttp.Context) error { return nil }).Name("users.show")

	route.SetInstance(kernel.Router())
	t.Cleanup(func() { route.SetInstance(nil) })

	assert.Equal(t, "/users/42", route.URL("users.show", map[string]any{"id": 42}))
	assert.True(t, route.Has("users.show"))
	assert.False(t, route.Has("users.missing"))
	assert.NotNil(t, route.GetInstance())
}

func TestFacadePanicsWithoutInstance(t *testing.T) {
	route.SetInstance(nil)
	assert.Panics(t, func() { route.URL("x") })
}

// URLFor is the checked form: an unknown name and a missing parameter are
// errors, where URL returns "" and a path with ":id" left in it.
func TestFacadeURLForReportsMistakes(t *testing.T) {
	app := foundation.New()
	require.NoError(t, app.Boot())
	kernel := genhttp.NewKernel(app, genhttp.KernelConfig{DisableStartupMessage: true})
	kernel.GET("/users/:id", func(ctx *genhttp.Context) error { return nil }).Name("users.show")

	route.SetInstance(kernel.Router())
	t.Cleanup(func() { route.SetInstance(nil) })

	link, err := route.URLFor("users.show", map[string]any{"id": 42})
	require.NoError(t, err)
	assert.Equal(t, "/users/42", link)

	_, err = route.URLFor("users.shwo", map[string]any{"id": 42})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `"users.shwo" is not defined`)

	_, err = route.URLFor("users.show")
	require.Error(t, err)
	assert.Contains(t, err.Error(), `"id"`)

	// URL keeps its released behaviour.
	assert.Equal(t, "", route.URL("users.shwo"))
}

// A handler reaches the checked form through its context.
func TestContextURLFor(t *testing.T) {
	app := foundation.New()
	require.NoError(t, app.Boot())
	kernel := genhttp.NewKernel(app, genhttp.KernelConfig{DisableStartupMessage: true})
	kernel.GET("/users/:id", func(ctx *genhttp.Context) error { return nil }).Name("users.show")
	kernel.GET("/links", func(ctx *genhttp.Context) error {
		good, err := ctx.URLFor("users.show", map[string]any{"id": 7})
		require.NoError(t, err)
		_, missing := ctx.URLFor("users.show")
		_, unknown := ctx.URLFor("nope")
		return ctx.JSONResponse(map[string]any{"good": good, "missing": missing != nil, "unknown": unknown != nil})
	})

	genhttp.NewTestCase(t, kernel).Get("/links").AssertOK().
		AssertJson(map[string]any{"good": "/users/7", "missing": true, "unknown": true})
}
