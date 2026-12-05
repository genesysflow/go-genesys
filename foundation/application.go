// Package foundation provides the core application bootstrapping.
// It orchestrates the entire framework lifecycle similar to Laravel.
package foundation

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/genesysflow/go-genesys/config"
	"github.com/genesysflow/go-genesys/container"
	"github.com/genesysflow/go-genesys/contracts"
	"github.com/genesysflow/go-genesys/env"
	"github.com/genesysflow/go-genesys/log"
	"github.com/genesysflow/go-genesys/providers"
	"github.com/samber/do/v2"
)

// Version is the framework release. `genesys new` pins new projects to
// it and `genesys --version` reports it, so it is bumped with every
// release; a test holds it to the newest release in CHANGELOG.md.
const Version = "1.7.0"

// Application is the main application container.
// It orchestrates the entire framework lifecycle.
type Application struct {
	*container.Container

	basePath    string
	environment string
	debug       bool
	booted      bool

	providers *providers.ProviderRegistry
	config    *config.Config
	logger    contracts.Logger

	bootingCallbacks    []func(contracts.Application)
	bootedCallbacks     []func(contracts.Application)
	bootChecks          []func(contracts.Application) error
	terminatingCallback []func(context.Context, contracts.Application)

	mu sync.RWMutex
}

// New creates a new Application instance.
func New(basePath ...string) *Application {
	app := &Application{
		Container:           container.New(),
		providers:           providers.NewRegistry(),
		config:              config.New(),
		bootingCallbacks:    make([]func(contracts.Application), 0),
		bootedCallbacks:     make([]func(contracts.Application), 0),
		terminatingCallback: make([]func(context.Context, contracts.Application), 0),
	}

	// Set base path
	if len(basePath) > 0 {
		app.basePath = basePath[0]
	} else {
		// Default to current working directory
		cwd, err := os.Getwd()
		if err == nil {
			app.basePath = cwd
		}
	}

	// Register the application itself
	app.registerBaseBindings()

	// Load environment, then configuration: providers read config in
	// their Register phase, so it must be available before any of them
	// runs (Laravel loads configuration before provider registration).
	app.loadEnvironment()
	app.loadConfig()

	// Debug mode puts the underlying error and a full Go stack trace in
	// the HTTP response body, so it defaults to off: a deployment that
	// merely forgot to say would otherwise leak internals — SQL text,
	// filesystem paths, dependency versions — to every client that can
	// trigger a 500. Opt in to debug; never opt out of it.
	app.environment = env.Get("APP_ENV", "local")
	app.debug = resolveDebug(app.config)

	return app
}

// registerBaseBindings registers the core bindings.
func (app *Application) registerBaseBindings() {
	// Register the application itself
	app.InstanceType(app)
	app.Instance("app", app)
	// Also register as the interface
	container.ProvideValue[contracts.Application](app.Container, app)

	// Register config
	app.InstanceType(app.config)
	app.Instance("config", app.config)
	container.ProvideValue[contracts.Config](app.Container, app.config)

	// Register default logger
	app.logger = log.New()
	app.InstanceType(app.logger) // This might register as *log.Logger
	app.Instance("logger", app.logger)
	container.ProvideValue[contracts.Logger](app.Container, app.logger)
}

// loadConfig loads the config/ directory when it exists. Errors are
// surfaced by Boot, which loads again; here the aim is only to have
// values available for provider Register calls.
func (app *Application) loadConfig() {
	configPath := app.ConfigPath()
	if _, err := os.Stat(configPath); err == nil {
		_ = app.config.Load(configPath)
	}
}

// loadEnvironment loads environment variables from .env files.
func (app *Application) loadEnvironment() {
	// Load .env file if it exists
	envPath := filepath.Join(app.basePath, ".env")
	env.LoadIfExists(envPath)

	// Load environment-specific .env file
	appEnv := env.Get("APP_ENV", "local")
	envPath = filepath.Join(app.basePath, ".env."+appEnv)
	env.LoadIfExists(envPath)
}

// Version returns the framework version.
func (app *Application) Version() string {
	return Version
}

// BasePath returns the base path of the application.
func (app *Application) BasePath() string {
	return app.basePath
}

// SetBasePath sets the base path of the application and reloads the
// environment and configuration from the new location.
func (app *Application) SetBasePath(path string) contracts.Application {
	app.basePath = path
	app.loadEnvironment()
	app.loadConfig()
	return app
}

// ConfigPath returns the path to the config directory.
func (app *Application) ConfigPath() string {
	return filepath.Join(app.basePath, "config")
}

// StoragePath returns the path to the storage directory.
func (app *Application) StoragePath() string {
	return filepath.Join(app.basePath, "storage")
}

// Environment returns the current environment.
func (app *Application) Environment() string {
	return app.environment
}

// IsEnvironment checks if the app is running in the given environment(s).
func (app *Application) IsEnvironment(envs ...string) bool {
	return slices.Contains(envs, app.environment)
}

// IsProduction checks if the app is running in production.
func (app *Application) IsProduction() bool {
	return app.environment == "production"
}

// IsLocal checks if the app is running locally.
func (app *Application) IsLocal() bool {
	return app.environment == "local"
}

// resolveDebug decides whether debug mode is on.
//
// Configuration wins where it says something, so turning debug off in
// config/app.yaml actually turns it off rather than being overridden by
// a stale environment variable; the variable is the fallback for a
// deployment with no config file to edit. Neither set is off.
func resolveDebug(cfg *config.Config) bool {
	if cfg != nil && cfg.Has("app.debug") {
		return cfg.GetBool("app.debug")
	}
	return env.GetBool("APP_DEBUG", false)
}

// IsDebug checks if debug mode is enabled.
func (app *Application) IsDebug() bool {
	return app.debug
}

// Config returns the configuration instance.
func (app *Application) Config() *config.Config {
	return app.config
}

// Logger returns the logger instance.
func (app *Application) Logger() contracts.Logger {
	return app.logger
}

// GetConfig returns the configuration instance (implements contracts.Application).
func (app *Application) GetConfig() contracts.Config {
	return app.config
}

// GetLogger returns the logger instance (implements contracts.Application).
func (app *Application) GetLogger() contracts.Logger {
	return app.logger
}

// BindValue binds a value to the container by name.
func (app *Application) BindValue(name string, value any) error {
	return app.Instance(name, value)
}

// SetLogger sets the logger instance.
func (app *Application) SetLogger(logger contracts.Logger) {
	app.logger = logger
	container.OverrideValue[contracts.Logger](app.Container, logger)
}

// Register registers a service provider with the application.
func (app *Application) Register(provider contracts.ServiceProvider) error {
	app.mu.Lock()
	defer app.mu.Unlock()

	providerName := providerKey(provider)

	// Check if already registered
	if app.providers.IsRegistered(providerName) {
		return nil
	}

	// Check if this is a deferrable provider. Deferred providers must
	// NOT join the boot-all registry: their Register has not run, so
	// Boot() calling their Boot would hand them a half-initialized
	// state (and mark them booted, defeating the deferral entirely).
	// They join the lifecycle when Make first resolves one of their
	// services.
	if deferrable, ok := provider.(contracts.DeferrableProvider); ok && deferrable.IsDeferred() {
		// Register for deferred loading
		for _, service := range provider.Provides() {
			app.providers.AddDeferred(service, provider)
		}
		return nil
	}

	// Add to registry
	app.providers.Register(provider)

	// Call the provider's Register method
	if err := provider.Register(app); err != nil {
		return fmt.Errorf("failed to register provider %s: %w", providerName, err)
	}

	app.providers.MarkRegistered(providerName)

	// If the application is already booted, boot this provider immediately
	if app.booted {
		if err := app.bootProvider(provider); err != nil {
			return err
		}
	}

	return nil
}

// providerKey identifies a provider's type by its full package path, the
// key every registered and booted check uses. A printed type name
// (reflect's String) is not unique: an application's
// providers.AppServiceProvider prints exactly like the framework's, and
// keyed that way the application's provider was taken for the framework's
// - already booted - and its Boot never ran.
func providerKey(provider contracts.ServiceProvider) string {
	t := reflect.TypeOf(provider)
	if t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	if t.PkgPath() == "" {
		return t.String()
	}
	return t.PkgPath() + "." + t.Name()
}

// bootProvider boots a single provider.
func (app *Application) bootProvider(provider contracts.ServiceProvider) error {
	providerName := providerKey(provider)

	if app.providers.IsBooted(providerName) {
		return nil
	}

	// Check if provider should be booted
	if bootable, ok := provider.(contracts.BootableProvider); ok {
		if !bootable.ShouldBoot() {
			return nil
		}
	}

	if err := provider.Boot(app); err != nil {
		return fmt.Errorf("failed to boot provider %s: %w", providerName, err)
	}

	app.providers.MarkBooted(providerName)
	return nil
}

// Boot boots the application and all registered providers.
func (app *Application) Boot() error {
	app.mu.Lock()

	if app.booted {
		app.mu.Unlock()
		return nil
	}

	// Load configuration
	configPath := app.ConfigPath()
	if _, err := os.Stat(configPath); err == nil {
		if err := app.config.Load(configPath); err != nil {
			app.mu.Unlock()
			return fmt.Errorf("failed to load config: %w", err)
		}
	}

	// Run booting callbacks
	for _, callback := range app.bootingCallbacks {
		callback(app)
	}

	app.mu.Unlock()

	// Boot all providers
	for _, provider := range app.providers.All() {
		if err := app.bootProvider(provider); err != nil {
			return err
		}
	}

	// Every provider has now had its say - a custom cache store, a disk
	// driver an application provider adds - so what the configuration
	// names can be checked against everything that exists.
	app.mu.RLock()
	checks := slices.Clone(app.bootChecks)
	app.mu.RUnlock()
	var problems []error
	for _, check := range checks {
		if err := check(app); err != nil {
			problems = append(problems, err)
		}
	}
	if err := errors.Join(problems...); err != nil {
		return err
	}

	app.mu.Lock()
	app.booted = true

	// Run booted callbacks
	for _, callback := range app.bootedCallbacks {
		callback(app)
	}
	app.mu.Unlock()

	return nil
}

// IsBooted returns true if the application has been booted.
func (app *Application) IsBooted() bool {
	app.mu.RLock()
	defer app.mu.RUnlock()
	return app.booted
}

// Booting registers a callback to be run before booting.
func (app *Application) Booting(callback func(contracts.Application)) {
	app.mu.Lock()
	defer app.mu.Unlock()
	app.bootingCallbacks = append(app.bootingCallbacks, callback)
}

// Booted registers a callback to be run after booting.
func (app *Application) Booted(callback func(contracts.Application)) {
	app.mu.Lock()
	defer app.mu.Unlock()

	if app.booted {
		callback(app)
		return
	}

	app.bootedCallbacks = append(app.bootedCallbacks, callback)
}

// AfterBoot registers a check that runs once every provider has booted,
// before the application counts as booted: an error from it fails Boot.
// A provider uses it to check configuration against what the providers
// after it may still add - a cache store an application provider
// registers, a filesystem driver it extends. On an application that has
// already booted, the check runs at once and its error is returned.
//
// It is not part of contracts.Application; a provider asserts for it:
//
//	if checker, ok := app.(interface {
//	    AfterBoot(func(contracts.Application) error) error
//	}); ok { ... }
func (app *Application) AfterBoot(check func(contracts.Application) error) error {
	app.mu.Lock()
	if app.booted {
		app.mu.Unlock()
		return check(app)
	}
	app.bootChecks = append(app.bootChecks, check)
	app.mu.Unlock()
	return nil
}

// Terminating registers a callback to be run during termination.
func (app *Application) Terminating(callback func(contracts.Application)) {
	app.mu.Lock()
	defer app.mu.Unlock()
	app.terminatingCallback = append(app.terminatingCallback, func(_ context.Context, app contracts.Application) { callback(app) })
}

// TerminatingContext registers a callback run during termination with the
// context TerminateWithContext was given - a graceful shutdown's deadline -
// for work that must finish within it: flushing traces, say. Callbacks
// run in the order they were registered, with Terminating's.
func (app *Application) TerminatingContext(callback func(ctx context.Context, app contracts.Application)) {
	app.mu.Lock()
	defer app.mu.Unlock()
	app.terminatingCallback = append(app.terminatingCallback, callback)
}

// Terminate terminates the application.
func (app *Application) Terminate() error {
	return app.TerminateWithContext(context.Background())
}

// TerminateWithContext terminates the application with context.
func (app *Application) TerminateWithContext(ctx context.Context) error {
	app.mu.Lock()
	callbacks := app.terminatingCallback
	app.mu.Unlock()

	// Run terminating callbacks
	for _, callback := range callbacks {
		callback(ctx, app)
	}

	// Shutdown the container
	// Note: samber/do may return marshaling errors during shutdown which are harmless
	err := app.ShutdownWithContext(ctx)
	if err != nil {
		// Ignore JSON marshaling errors from samber/do - they don't affect shutdown
		if strings.Contains(err.Error(), "marshaling error") {
			return nil
		}
		return err
	}
	return nil
}

// Make resolves a service by name from the container.
func (app *Application) Make(name string) (any, error) {
	// Check for deferred provider
	if provider, ok := app.providers.GetDeferred(name); ok {
		providerName := providerKey(provider)
		if !app.providers.IsRegistered(providerName) {
			if err := provider.Register(app); err != nil {
				return nil, err
			}
			app.providers.MarkRegistered(providerName)
			if err := app.bootProvider(provider); err != nil {
				return nil, err
			}
		}
	}

	return app.Container.Make(name)
}

// MustMake resolves a service by name, panicking on error.
func (app *Application) MustMake(name string) any {
	service, err := app.Make(name)
	if err != nil {
		panic(fmt.Sprintf("application: failed to resolve service '%s': %v", name, err))
	}
	return service
}

// Invoke resolves a service by type from the application container.
func Invoke[T any](app *Application) (T, error) {
	return container.Invoke[T](app.Container)
}

// MustInvoke resolves a service by type, panicking on error.
func MustInvoke[T any](app *Application) T {
	return container.MustInvoke[T](app.Container)
}

// Provide registers a service with the application container.
func Provide[T any](app *Application, factory func(*do.RootScope) (T, error)) {
	container.Provide[T](app.Container, factory)
}

// ProvideValue registers an existing value with the application container.
func ProvideValue[T any](app *Application, value T) {
	container.ProvideValue[T](app.Container, value)
}

// ProvideNamedValue registers a named existing value with the application container.
func ProvideNamedValue[T any](app *Application, name string, value T) {
	container.ProvideNamedValue[T](app.Container, name, value)
}

// ProvideTransient registers a transient service with the application container.
func ProvideTransient[T any](app *Application, factory func(*do.RootScope) (T, error)) {
	container.ProvideTransient[T](app.Container, factory)
}
