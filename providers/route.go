package providers

import (
	"fmt"
	"path/filepath"
	"reflect"
	"sync"

	"github.com/genesysflow/go-genesys/container"
	"github.com/genesysflow/go-genesys/contracts"
	facaderoute "github.com/genesysflow/go-genesys/facades/route"
	"github.com/genesysflow/go-genesys/http"
	"github.com/genesysflow/go-genesys/http/middleware"
	"github.com/genesysflow/go-genesys/internal/registration"
)

// RouteServiceProvider registers HTTP routing services.
type RouteServiceProvider struct {
	BaseProvider

	// Routes is a function that defines the application routes.
	// Set this before registering the provider.
	Routes func(router *http.Router)

	// Middleware is a list of global middleware to apply.
	Middleware []http.MiddlewareFunc

	// KernelConfig is optional kernel configuration.
	KernelConfig *http.KernelConfig

	// kernel is the cached HTTP kernel
	kernel *http.Kernel
}

// Register registers the routing services.
func (p *RouteServiceProvider) Register(app contracts.Application) error {
	p.app = app

	// Create HTTP kernel
	if p.KernelConfig != nil {
		p.kernel = http.NewKernel(app, *p.KernelConfig)
	} else {
		p.kernel = http.NewKernel(app)
	}

	// Apply global middleware
	if len(p.Middleware) > 0 {
		p.kernel.Use(p.Middleware...)
	}

	// Bind to container with type-safe registration
	// Access the embedded Container field via reflection to avoid import cycles
	appValue := reflect.ValueOf(app)
	if appValue.Kind() == reflect.Ptr {
		appValue = appValue.Elem()
	}

	containerField := appValue.FieldByName("Container")
	if containerField.IsValid() && !containerField.IsNil() {
		// Extract the *container.Container from the reflect.Value
		containerPtr := containerField.Interface().(*container.Container)
		// Use type-safe ProvideNamedValue
		container.ProvideNamedValue[*http.Kernel](containerPtr, "http.kernel", p.kernel)
		container.ProvideNamedValue[*http.Router](containerPtr, "router", p.kernel.Router())
	} else {
		// Fallback to BindValue if Container field not accessible
		app.BindValue("http.kernel", p.kernel)
		app.BindValue("router", p.kernel.Router())
	}

	app.InstanceType(p.kernel)
	app.InstanceType(p.kernel.Router())
	facaderoute.SetInstance(p.kernel.Router())

	return nil
}

// Boot bootstraps the routing services.
//
// A route file that panics while registering - a check that found the
// routes wired wrong, say - fails the boot with its message, rather than
// taking the process down with a stack trace. So does a name the route
// files gave that the application does not have: a guard no provider
// registered, for one.
func (p *RouteServiceProvider) Boot(app contracts.Application) (err error) {
	if p.Routes == nil || p.kernel == nil {
		return nil
	}

	defer func() {
		if recovered := recover(); recovered != nil {
			if asError, ok := recovered.(error); ok {
				err = fmt.Errorf("routes: %w", asError)
				return
			}
			err = fmt.Errorf("routes: %v", recovered)
		}
	}()
	// What the route files name that only the booted application can
	// confirm - a guard, say - is checked now, once, rather than on
	// every request that reaches it.
	checks := registration.Collect(func() { p.Routes(p.kernel.Router()) })
	if err := registration.Run(app, checks); err != nil {
		return fmt.Errorf("routes: %w", err)
	}
	return nil
}

// Provides returns the services this provider registers.
func (p *RouteServiceProvider) Provides() []string {
	return []string{
		"http.kernel",
		"router",
	}
}

// Kernel returns the HTTP kernel.
func (p *RouteServiceProvider) Kernel() *http.Kernel {
	return p.kernel
}

// kernelBuild is the outcome of HTTPKernel for one application, kept so a
// second call reports the first one's failure rather than handing back
// the half-registered kernel it left behind.
type kernelBuild struct {
	kernel *http.Kernel
	err    error
}

// HTTPKernel returns the application's HTTP kernel, built the one way
// `serve`, `route:list` and testutil/apptest all build it: from the route
// callback, global middleware and *http.KernelConfig the application bound
// (genesys.Configure binds all three), through a RouteServiceProvider, so
// the kernel, the "router" and the route facade are bound in the container
// before the route files run, and a route file can resolve *http.Kernel.
//
// The application is booted if it was not already. A route file that
// panics - a misspelt route name in a template, a middleware alias that
// does not exist, a policy that does not fit - is returned as the error,
// with no kernel: a server must not start with half its routes missing.
//
// Calling it again returns the same kernel, or the same error.
//
// Call it before the application boots or after Boot returns - from a
// command, say - never from a provider's Boot or a Booted callback: it
// registers a provider and boots the application itself.
//
// An application that binds no routes gets a welcome page at / and a
// health check at /health; one that binds no middleware gets a request ID,
// panic recovery, the request log, CORS and maintenance mode.
func HTTPKernel(app contracts.Application) (*http.Kernel, error) {
	// One build per application: a concurrent second caller waits for
	// the first one's outcome instead of seeing its half-built kernel.
	lock, _ := kernelBuildLocks.LoadOrStore(app, &sync.Mutex{})
	lock.(*sync.Mutex).Lock()
	defer lock.(*sync.Mutex).Unlock()

	if built, err := container.Resolve[*kernelBuild](app); err == nil && built != nil {
		return built.kernel, built.err
	}

	kernel, err := buildHTTPKernel(app)
	if err != nil {
		kernel = nil
	}
	app.InstanceType(&kernelBuild{kernel: kernel, err: err})
	// The outcome is published, so later callers find it without the
	// lock; dropping it keeps the map from holding every application.
	kernelBuildLocks.Delete(app)
	return kernel, err
}

// kernelBuildLocks holds a *sync.Mutex per application while its HTTP
// kernel is being built.
var kernelBuildLocks sync.Map

func buildHTTPKernel(app contracts.Application) (*http.Kernel, error) {
	routes, err := container.Resolve[func(*http.Router)](app)
	if err != nil || routes == nil {
		routes = defaultRoutes
	}

	middleware, err := container.Resolve[[]http.MiddlewareFunc](app)
	if err != nil || middleware == nil {
		middleware = defaultMiddleware(app)
	}

	// Optional: without one the kernel uses http.DefaultKernelConfig().
	var kernelConfig *http.KernelConfig
	if cfg, err := container.Resolve[*http.KernelConfig](app); err == nil {
		kernelConfig = cfg
	}

	provider := &RouteServiceProvider{
		Routes:       routes,
		Middleware:   middleware,
		KernelConfig: kernelConfig,
	}
	// Registering an already-booted application boots the provider on the
	// spot, so its routes' failure is Register's error; otherwise it is
	// Boot's.
	if err := app.Register(provider); err != nil {
		return nil, err
	}
	if err := app.Boot(); err != nil {
		return nil, err
	}

	if kernel := provider.Kernel(); kernel != nil {
		return kernel, nil
	}
	// Register dedupes by type: the application registered a
	// RouteServiceProvider of its own, which built the kernel.
	kernel, err := container.Resolve[*http.Kernel](app)
	if err != nil || kernel == nil {
		return nil, fmt.Errorf("no HTTP kernel available - register a RouteServiceProvider: %w", err)
	}
	return kernel, nil
}

// defaultRoutes are what an application that binds no routes serves.
func defaultRoutes(r *http.Router) {
	r.GET("/", func(ctx *http.Context) error {
		return ctx.JSONResponse(map[string]any{
			"message": "Welcome to Go-Genesys!",
			"version": "1.0.0",
		})
	})

	r.GET("/health", func(ctx *http.Context) error {
		return ctx.JSONResponse(map[string]any{
			"status": "ok",
		})
	})
}

// defaultMiddleware is the global stack of an application that binds none.
func defaultMiddleware(app contracts.Application) []http.MiddlewareFunc {
	logger := app.GetLogger()
	return []http.MiddlewareFunc{
		middleware.RequestID(),
		middleware.Recover(logger),
		middleware.Logger(logger),
		middleware.CORS(),
		middleware.Maintenance(middleware.MaintenanceConfig{
			Path: filepath.Join(app.BasePath(), middleware.DefaultDownFilePath),
		}),
	}
}
