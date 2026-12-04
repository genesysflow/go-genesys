package commands

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/genesysflow/go-genesys/container"
	"github.com/genesysflow/go-genesys/foundation"
	"github.com/genesysflow/go-genesys/http"
	"github.com/genesysflow/go-genesys/providers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServeCommand_WithoutKernelConfig(t *testing.T) {
	// Create a test application
	app := foundation.New()

	// Register logger provider
	require.NoError(t, app.Register(&providers.LogServiceProvider{}))

	// Define test routes
	testRoutes := func(r *http.Router) {
		r.GET("/test", func(ctx *http.Context) error {
			return ctx.JSONResponse(map[string]any{"test": "ok"})
		})
	}
	app.InstanceType(testRoutes)

	// Boot the app
	err := app.Boot()
	require.NoError(t, err)

	// Resolve routes to verify it's registered
	routes, err := container.Resolve[func(*http.Router)](app)
	assert.NoError(t, err)
	assert.NotNil(t, routes)

	// Verify kernel config is not in container
	_, err = container.Resolve[*http.KernelConfig](app)
	assert.Error(t, err, "kernel config should not be in container")
}

func TestServeCommand_WithKernelConfig(t *testing.T) {
	// Create a test application
	app := foundation.New()

	// Register logger provider
	require.NoError(t, app.Register(&providers.LogServiceProvider{}))

	// Define test routes
	testRoutes := func(r *http.Router) {
		r.GET("/test", func(ctx *http.Context) error {
			return ctx.JSONResponse(map[string]any{"test": "ok"})
		})
	}
	app.InstanceType(testRoutes)

	// Define custom kernel config
	kernelConfig := &http.KernelConfig{
		AppName:           "TestApp",
		ServerHeader:      "TestServer",
		BodyLimit:         100 * 1024 * 1024, // 100MB
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      60 * time.Second,
		EnablePrintRoutes: true,
	}
	app.InstanceType(kernelConfig)

	// Boot the app
	err := app.Boot()
	require.NoError(t, err)

	// Resolve kernel config to verify it's registered
	resolvedConfig, err := container.Resolve[*http.KernelConfig](app)
	assert.NoError(t, err)
	assert.NotNil(t, resolvedConfig)
	assert.Equal(t, "TestApp", resolvedConfig.AppName)
	assert.Equal(t, "TestServer", resolvedConfig.ServerHeader)
	assert.Equal(t, 100*1024*1024, resolvedConfig.BodyLimit)
	assert.Equal(t, 60*time.Second, resolvedConfig.ReadTimeout)
	assert.Equal(t, 60*time.Second, resolvedConfig.WriteTimeout)
	assert.Equal(t, true, resolvedConfig.EnablePrintRoutes)
}

func TestServeCommand_KernelConfigAppliedToProvider(t *testing.T) {
	// Create a test application
	app := foundation.New()

	// Register logger provider
	require.NoError(t, app.Register(&providers.LogServiceProvider{}))

	// Define test routes
	testRoutes := func(r *http.Router) {
		r.GET("/test", func(ctx *http.Context) error {
			return ctx.JSONResponse(map[string]any{"test": "ok"})
		})
	}

	// Define custom kernel config with specific body limit
	expectedBodyLimit := 100 * 1024 * 1024 // 100MB
	kernelConfig := &http.KernelConfig{
		AppName:      "TestApp",
		ServerHeader: "TestServer",
		BodyLimit:    expectedBodyLimit,
	}

	// Simulate what runServer does
	var routesCallback func(*http.Router)
	var kernelConfigFromContainer *http.KernelConfig
	var globalMiddleware []http.MiddlewareFunc

	app.InstanceType(testRoutes)
	app.InstanceType(kernelConfig)

	// Simulate resolution from container
	if routes, err := container.Resolve[func(*http.Router)](app); err == nil {
		routesCallback = routes
	}

	if cfg, err := container.Resolve[*http.KernelConfig](app); err == nil {
		kernelConfigFromContainer = cfg
	}

	if mw, err := container.Resolve[[]http.MiddlewareFunc](app); err == nil {
		globalMiddleware = mw
	}

	// Create route provider with resolved config
	routeProvider := &providers.RouteServiceProvider{
		Routes:       routesCallback,
		Middleware:   globalMiddleware,
		KernelConfig: kernelConfigFromContainer,
	}

	// Verify config was resolved and passed to provider
	assert.NotNil(t, routeProvider.KernelConfig, "kernel config should be set on provider")
	assert.Equal(t, expectedBodyLimit, routeProvider.KernelConfig.BodyLimit, "body limit should match")
	assert.Equal(t, "TestApp", routeProvider.KernelConfig.AppName)
	assert.Equal(t, "TestServer", routeProvider.KernelConfig.ServerHeader)

	// Register and boot to ensure it works end-to-end
	require.NoError(t, app.Register(routeProvider))
	err := app.Boot()
	require.NoError(t, err)

	// Verify the kernel was created with the config
	kernel := routeProvider.Kernel()
	assert.NotNil(t, kernel)
}

func TestServeCommand_DefaultsWhenNoConfig(t *testing.T) {
	// Create a test application
	app := foundation.New()

	// Register logger provider
	require.NoError(t, app.Register(&providers.LogServiceProvider{}))

	// Simulate what runServer does without any config
	var routesCallback func(*http.Router)
	var kernelConfigFromContainer *http.KernelConfig
	var globalMiddleware []http.MiddlewareFunc

	// Try to resolve (should fail gracefully)
	if routes, err := container.Resolve[func(*http.Router)](app); err == nil {
		routesCallback = routes
	}

	if cfg, err := container.Resolve[*http.KernelConfig](app); err == nil {
		kernelConfigFromContainer = cfg
	}

	if mw, err := container.Resolve[[]http.MiddlewareFunc](app); err == nil {
		globalMiddleware = mw
	}

	// Create route provider without config (should use defaults)
	routeProvider := &providers.RouteServiceProvider{
		Routes:       routesCallback,
		Middleware:   globalMiddleware,
		KernelConfig: kernelConfigFromContainer,
	}

	// Verify config is nil (will use defaults in the provider)
	assert.Nil(t, routeProvider.KernelConfig, "kernel config should be nil when not provided")

	// Register and boot to ensure it works with defaults
	require.NoError(t, app.Register(routeProvider))
	err := app.Boot()
	require.NoError(t, err)

	// Verify the kernel was created with default config
	kernel := routeProvider.Kernel()
	assert.NotNil(t, kernel)
}

func TestServeCommand_Creation(t *testing.T) {
	// Create a test application
	app := foundation.New()

	// Register logger provider
	require.NoError(t, app.Register(&providers.LogServiceProvider{}))
	err := app.Boot()
	require.NoError(t, err)

	// Create the serve command
	cmd := ServeCommand(app)

	assert.NotNil(t, cmd)
	assert.Equal(t, "serve", cmd.Use)
	assert.Equal(t, "Run the development server", cmd.Short)

	// Verify flags
	portFlag := cmd.Flags().Lookup("port")
	assert.NotNil(t, portFlag)
	assert.Equal(t, "3000", portFlag.DefValue)

	hostFlag := cmd.Flags().Lookup("host")
	assert.NotNil(t, hostFlag)
	assert.Equal(t, "localhost", hostFlag.DefValue)
}

func TestServeCommand_KernelConfigOverride(t *testing.T) {
	// Verify container override behavior: when InstanceType is called multiple times
	// with the same type, the container uses OverrideNamedValue (see container.go:183-184)
	app := foundation.New()

	// Register logger provider
	require.NoError(t, app.Register(&providers.LogServiceProvider{}))

	// Register first config
	firstConfig := &http.KernelConfig{
		AppName:   "FirstApp",
		BodyLimit: 10 * 1024 * 1024,
	}
	err := app.InstanceType(firstConfig)
	require.NoError(t, err)

	// Verify first config is registered
	resolvedFirst, err := container.Resolve[*http.KernelConfig](app)
	require.NoError(t, err)
	assert.Equal(t, "FirstApp", resolvedFirst.AppName)

	// Override with second config - container.Instance checks if binding exists
	// and calls do.OverrideNamedValue when it does (container.go:183)
	secondConfig := &http.KernelConfig{
		AppName:   "SecondApp",
		BodyLimit: 50 * 1024 * 1024,
	}
	err = app.InstanceType(secondConfig)
	require.NoError(t, err)

	// Verify second config replaced the first
	resolvedSecond, err := container.Resolve[*http.KernelConfig](app)
	require.NoError(t, err)
	assert.Equal(t, "SecondApp", resolvedSecond.AppName, "second config should override first")
	assert.Equal(t, 50*1024*1024, resolvedSecond.BodyLimit, "second config values should be used")
}

// A route file that fails stops `serve` with its error. Before, the
// failure was dropped and the server started with routes missing; the
// command is run against an already-booted application, as genesys.Run
// hands it over, on a port of its own so a regression shows as a server
// that started rather than a test that hangs.
func TestServeRefusesToStartWhenRoutesFail(t *testing.T) {
	app := foundation.New(t.TempDir())
	app.InstanceType(func(r *http.Router) {
		r.GET("/before", func(ctx *http.Context) error { return nil })
		panic(`route "posts.shwo" is not defined`)
	})
	require.NoError(t, app.Boot())

	cmd := ServeCommand(app)
	cmd.SetArgs([]string{"--port", "3201", "--host", "127.0.0.1"})
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true

	done := make(chan error, 1)
	go func() { done <- cmd.Execute() }()

	select {
	case err := <-done:
		require.Error(t, err)
		assert.Contains(t, err.Error(), `route "posts.shwo" is not defined`)
		assert.Contains(t, err.Error(), "not started")
	case <-time.After(5 * time.Second):
		t.Fatal("serve started although the routes failed to register")
	}
}

// The port defaults to PORT, which the scaffolded .env sets.
func TestServePortDefaultsFromTheEnvironment(t *testing.T) {
	app := foundation.New(t.TempDir())

	t.Setenv("PORT", "3201")
	assert.Equal(t, "3201", ServeCommand(app).Flags().Lookup("port").DefValue)

	t.Setenv("PORT", "")
	assert.Equal(t, "3000", ServeCommand(app).Flags().Lookup("port").DefValue)
}

// The scaffolded .env sets PORT, and that is what serve listens on.
func TestServePortDefaultsFromDotEnv(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, ".env"), []byte("PORT=3201\n"), 0o600))

	// Absent from the process, so the .env is what supplies it; restored
	// with whatever the test runner had.
	t.Setenv("PORT", "")
	require.NoError(t, os.Unsetenv("PORT"))

	app := foundation.New(root)
	assert.Equal(t, "3201", ServeCommand(app).Flags().Lookup("port").DefValue)
}
