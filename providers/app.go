package providers

import (
	"github.com/genesysflow/go-genesys/container"
	"github.com/genesysflow/go-genesys/contracts"
	"github.com/genesysflow/go-genesys/env"
	"github.com/genesysflow/go-genesys/errors"
	facadeconfig "github.com/genesysflow/go-genesys/facades/config"
)

// AppServiceProvider registers core application services.
type AppServiceProvider struct {
	BaseProvider
}

// Register registers the application services.
func (p *AppServiceProvider) Register(app contracts.Application) error {
	p.app = app

	// Register environment helper
	envHelper := env.NewHelper()
	app.InstanceType(envHelper)
	app.BindValue("env", envHelper)

	// Register error handler
	logger := app.GetLogger()
	handler := errors.NewHandler(errors.Config{
		Debug:  app.IsDebug(),
		Logger: logger,
	})
	app.InstanceType(handler)
	app.BindValue("error.handler", handler)

	return nil
}

// Boot bootstraps the application services.
func (p *AppServiceProvider) Boot(app contracts.Application) error {
	// Configuration is loaded by now; expose it through the facade.
	if cfg := app.GetConfig(); cfg != nil {
		facadeconfig.SetInstance(cfg)
	}
	// The handler was made with the logger the application had when this
	// provider registered - before the log provider, which registers
	// after it, made the configured one the application's. Report to
	// that one, so LOG_LEVEL and LOG_CHANNEL apply to reported errors.
	if handler, err := container.Resolve[*errors.Handler](app); err == nil && handler != nil {
		handler.SetLogger(app.GetLogger())
	}
	return nil
}

// Provides returns the services this provider registers.
func (p *AppServiceProvider) Provides() []string {
	return []string{
		"config",
		"env",
		"error.handler",
	}
}
