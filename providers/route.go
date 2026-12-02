package providers

import (
	"fmt"
	"reflect"

	"github.com/genesysflow/go-genesys/container"
	"github.com/genesysflow/go-genesys/contracts"
	facaderoute "github.com/genesysflow/go-genesys/facades/route"
	"github.com/genesysflow/go-genesys/http"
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
// taking the process down with a stack trace.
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
	p.Routes(p.kernel.Router())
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
