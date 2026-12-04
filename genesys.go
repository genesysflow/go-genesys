// Package genesys is the front door of a Go-Genesys application: one
// fluent builder that configures everything bootstrap/app.go used to
// wire by hand, the way Laravel's bootstrap/app.php does.
//
//	func App(basePath ...string) *foundation.Application {
//	    return genesys.Configure(basePath...).
//	        WithProviders(&providers.AppServiceProvider{}).
//	        WithRouting(func(routing *genesys.Routing) {
//	            routing.Web(routes.Web).
//	                API(routes.API).
//	                Health("/up")
//	        }).
//	        WithMiddleware(func(middleware *genesys.Middleware) {
//	            middleware.ValidateCSRFTokens()
//	        }).
//	        Create()
//	}
//
//	func main() {
//	    genesys.Run(bootstrap.App())
//	}
//
// The builder is a convenience over the framework's service providers,
// not a replacement for them: Create registers the same providers an
// application could register itself, and binds the routes, middleware and
// HTTP configuration where `serve` and the test helpers already look for
// them. An application that outgrows it can register providers directly.
package genesys

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/genesysflow/go-genesys/auth"
	"github.com/genesysflow/go-genesys/config"
	"github.com/genesysflow/go-genesys/console"
	"github.com/genesysflow/go-genesys/console/cli"
	"github.com/genesysflow/go-genesys/container"
	"github.com/genesysflow/go-genesys/contracts"
	"github.com/genesysflow/go-genesys/database/migrations"
	"github.com/genesysflow/go-genesys/database/seed"
	"github.com/genesysflow/go-genesys/events"
	"github.com/genesysflow/go-genesys/foundation"
	"github.com/genesysflow/go-genesys/http"
	httpmw "github.com/genesysflow/go-genesys/http/middleware"
	"github.com/genesysflow/go-genesys/internal/registration"
	"github.com/genesysflow/go-genesys/providers"
	"github.com/genesysflow/go-genesys/queue"
	"github.com/genesysflow/go-genesys/schedule"
	"github.com/spf13/cobra"
	"go.opentelemetry.io/otel/trace"
)

// Builder configures an application before it is created. Start one with
// Configure, chain the With* methods, and finish with Create.
type Builder struct {
	basePath string

	providers    []contracts.ServiceProvider
	userProvider auth.UserProvider
	policies     []auth.PolicyBinding

	routing    []func(*Routing)
	middleware []func(*Middleware)
	server     []func(*http.KernelConfig)

	migrations       []migrations.Migration
	beforeMigrations func() error
	seeders          []func(*seed.Runner)
	schedule         []func(*schedule.Schedule)
	jobs             []queue.Job
	events           []func(*events.Dispatcher)
	config           []config.Binding

	commands []*cli.Command
	cobra    []func(contracts.Application, *cobra.Command)
	name     string
	short    string
	long     string

	tracing func(contracts.Application) (trace.TracerProvider, error)

	booted []func(contracts.Application)
}

// Configure starts configuring an application rooted at basePath - the
// directory holding config/, resources/ and storage/. It defaults to the
// working directory, which is where the binary runs from; tests pass the
// application root explicitly, since a package's tests run in their own
// directory.
func Configure(basePath ...string) *Builder {
	root := "."
	if len(basePath) > 0 && basePath[0] != "" {
		root = basePath[0]
	}
	return &Builder{basePath: root}
}

// WithProviders registers the application's own service providers. They
// register after the framework's, so they can resolve anything the
// framework provides.
//
// Passing one of the framework's providers configures it instead of
// adding a second copy: &providers.DatabaseServiceProvider{Config: cfg}
// takes the place of the default database provider.
func (b *Builder) WithProviders(providers ...contracts.ServiceProvider) *Builder {
	b.providers = append(b.providers, providers...)
	return b
}

// WithAuth sets where users are retrieved from, which turns on the "web"
// session guard (and the "api" token guard, when the provider can look up
// tokens):
//
//	WithAuth(auth.NewORMUserProvider[models.User]())
func (b *Builder) WithAuth(users auth.UserProvider) *Builder {
	b.userProvider = users
	return b
}

// WithPolicies binds the application's authorization policies to the
// models they govern - Laravel's AuthServiceProvider $policies - with the
// model named by its type:
//
//	WithPolicies(
//	    auth.PolicyFor[models.Post](&policies.PostPolicy{}),
//	    auth.PolicyFor[models.Comment](&policies.CommentPolicy{}),
//	)
//
// They are registered on the gate as soon as it exists, before any
// provider boots. A policy RegisterPolicy would refuse - an ability with
// the wrong signature, or one taking another model than the one it is
// bound to - stops the application at boot.
func (b *Builder) WithPolicies(policies ...auth.PolicyBinding) *Builder {
	b.policies = append(b.policies, policies...)
	return b
}

// WithRouting declares the application's route files. See Routing.
func (b *Builder) WithRouting(fn func(routing *Routing)) *Builder {
	b.routing = append(b.routing, fn)
	return b
}

// WithMiddleware adjusts the global middleware stack and the web and api
// groups. See Middleware.
func (b *Builder) WithMiddleware(fn func(middleware *Middleware)) *Builder {
	b.middleware = append(b.middleware, fn)
	return b
}

// WithServer adjusts the HTTP server's settings - body limit, timeouts,
// trusted proxies - starting from http.DefaultKernelConfig():
//
//	WithServer(func(server *http.KernelConfig) {
//	    server.BodyLimit = 100 * 1024 * 1024
//	})
func (b *Builder) WithServer(fn func(server *http.KernelConfig)) *Builder {
	b.server = append(b.server, fn)
	return b
}

// WithMigrations lists the application's migrations, in the order they
// run. `make:migration` adds new ones to this list for you, so keep the
// marker comment it looks for:
//
//	WithMigrations(
//	    &m.CreateUsersTable{},
//	    // DO NOT DELETE: Add new migrations here
//	)
func (b *Builder) WithMigrations(migrations ...migrations.Migration) *Builder {
	b.migrations = append(b.migrations, migrations...)
	return b
}

// BeforeMigrations runs fn before any migration does - to enable an
// extension, say.
func (b *Builder) BeforeMigrations(fn func() error) *Builder {
	b.beforeMigrations = fn
	return b
}

// WithSeeders registers the seeders `db:seed` runs.
func (b *Builder) WithSeeders(fn func(seeders *seed.Runner)) *Builder {
	b.seeders = append(b.seeders, fn)
	return b
}

// WithSchedule defines the tasks `schedule:run` and `schedule:work` run -
// Laravel's routes/console.php schedule:
//
//	WithSchedule(func(s *schedule.Schedule) {
//	    s.Call(tasks.PruneStaleDrafts).DailyAt("03:00")
//	})
func (b *Builder) WithSchedule(fn func(s *schedule.Schedule)) *Builder {
	b.schedule = append(b.schedule, fn)
	return b
}

// WithJobs registers the application's queued jobs, so a worker can turn
// a payload back into the job that pushed it:
//
//	WithJobs(&jobs.PublishPost{}, &jobs.WeeklyDigest{})
//
// A job is stored under its type's name - "example.com/app/jobs.PublishPost"
// - unless it pins one with a JobName() method. Pin one before moving or
// renaming a job type that may have payloads waiting in a queue.
func (b *Builder) WithJobs(jobs ...queue.Job) *Builder {
	b.jobs = append(b.jobs, jobs...)
	return b
}

// WithEvents registers the application's event listeners - Laravel's
// EventServiceProvider - with the listener's event type checked by the
// compiler rather than matched by name:
//
//	WithEvents(func(dispatcher *events.Dispatcher) {
//	    events.Listen(dispatcher, listeners.QueuePublishing)
//	})
func (b *Builder) WithEvents(fn func(dispatcher *events.Dispatcher)) *Builder {
	b.events = append(b.events, fn)
	return b
}

// WithConfig reads configuration sections into typed structs and binds
// them in the container, so the application reads settings.URL rather
// than GetString("app.url"):
//
//	WithConfig(config.Bind[settings.App]("app"), config.Bind[settings.Blog]("blog"))
//
//	app := container.MustResolve[*settings.App](application)
//
// A section that does not fit its struct - a required key missing, "yes"
// where a number belongs - stops the application at boot with every
// problem listed. See config.Section for the struct tags.
func (b *Builder) WithConfig(sections ...config.Binding) *Builder {
	b.config = append(b.config, sections...)
	return b
}

// WithTracing traces the application with the provider setup returns -
// typically otlp.FromEnv, which exports over OTLP to the endpoint
// OTEL_EXPORTER_OTLP_ENDPOINT names:
//
//	WithTracing(otlp.FromEnv)
//
// Every request that reaches a route, or a Fallback, gets a span (one
// that matches nothing falls through to Fiber's 404 untraced), and the
// queries, outgoing HTTP calls and jobs it makes under ctx.Context() are
// its children; queue:work traces each job, as a child of the request
// that dispatched it, and every console command gets a span of its own. setup runs once the
// configuration has loaded; a nil provider leaves tracing off, and an
// error stops Create. A provider with a Shutdown method is flushed when
// the application terminates.
func (b *Builder) WithTracing(setup func(app contracts.Application) (trace.TracerProvider, error)) *Builder {
	b.tracing = setup
	return b
}

// WithCommands adds the application's own console commands to the CLI:
//
//	WithCommands(console.BlogStats(), console.PruneDrafts())
func (b *Builder) WithCommands(commands ...*cli.Command) *Builder {
	b.commands = append(b.commands, commands...)
	return b
}

// WithCobra hands the CLI's root Cobra command to fn, for commands
// written directly against Cobra. A new command is better written as a
// cli.Command - what `make:command` generates - and listed with
// WithCommands; WithCobra is for one that needs Cobra itself:
//
//	WithCobra(func(app contracts.Application, root *cobra.Command) {
//	    root.AddCommand(console.ReportCommand(app))
//	})
func (b *Builder) WithCobra(fn func(app contracts.Application, root *cobra.Command)) *Builder {
	b.cobra = append(b.cobra, fn)
	return b
}

// WithName names the application's CLI, and optionally describes it: the
// first description is the one-liner `--help` shows, the second the long
// form. The name defaults to the base directory's name.
func (b *Builder) WithName(name string, description ...string) *Builder {
	b.name = name
	if len(description) > 0 {
		b.short = description[0]
	}
	if len(description) > 1 {
		b.long = description[1]
	}
	return b
}

// Booted runs fn once every provider has booted.
func (b *Builder) Booted(fn func(app contracts.Application)) *Builder {
	b.booted = append(b.booted, fn)
	return b
}

// Create builds the application: it registers the framework's providers
// and the application's, then binds the routes, middleware and server
// settings for `serve` and the test helpers. It does not boot the
// application; Run does, or call app.Boot() yourself.
//
// Every callback given to the builder runs here, before Create returns,
// so a mistake in one surfaces when the application is built rather than
// on the first request.
func (b *Builder) Create() *foundation.Application {
	app := foundation.New(b.basePath)

	// First, so its Boot - which reports every provider that failed to
	// register - runs before the half-registered provider's own Boot does.
	failures := &registrationFailures{}
	_ = app.Register(failures)

	for _, provider := range b.providerList() {
		failures.add(app.Register(provider))
	}

	for _, job := range b.jobs {
		failures.add(registerJob(job))
	}
	if len(b.events) > 0 {
		dispatcher, err := container.Resolve[*events.Dispatcher](app)
		switch {
		case err == nil:
			for _, fn := range b.events {
				fn(dispatcher)
			}
		case !failures.any():
			panic("genesys: WithEvents needs the event dispatcher, but none is registered: " + err.Error())
		}
		// Otherwise a provider failed to register - the event provider,
		// most likely - and that failure, which Boot reports, is the
		// cause worth reading.
	}

	// Built after the providers have registered, so the logger the
	// request log writes to is the configured one, not the bootstrap one.
	middleware := newMiddleware(app)
	// A guard the global or group middleware names is checked when the
	// routes register, with theirs: the guards exist only once the
	// application has booted.
	middleware.checks = registration.Collect(func() {
		for _, fn := range b.middleware {
			fn(middleware)
		}
	})
	if provider := b.tracer(app); provider != nil {
		// Outermost, so the request's span covers everything else.
		middleware.global = append([]http.MiddlewareFunc{httpmw.Trace(provider)}, middleware.global...)
	}

	routing := newRouting()
	for _, fn := range b.routing {
		fn(routing)
	}

	server := http.DefaultKernelConfig()
	if name := app.GetConfig().GetString("app.name"); name != "" {
		server.AppName = name
	}
	for _, fn := range b.server {
		fn(&server)
	}
	server.PreRouting = append(server.PreRouting, middleware.preRouting...)
	app.InstanceType(&server)

	name, short, long := b.consoleNames(app)
	commands, cobraHooks := b.commands, b.cobra
	failures.add(app.Register(&console.ConsoleServiceProvider{
		AppName:    name,
		AppShort:   short,
		AppLong:    long,
		Routes:     routing.register(middleware),
		Middleware: middleware.globalStack(),
		Commands: func(root *cobra.Command) {
			framework := slices.Clone(root.Commands())
			for _, command := range commands {
				root.AddCommand(command.Cobra(app))
			}
			for _, fn := range cobraHooks {
				fn(app, root)
			}
			bindRouterForCommands(app, root, framework)
		},
	}))

	for _, fn := range b.booted {
		app.Booted(fn)
	}

	return app
}

// registerJob registers a WithJobs job, returning what RegisterJobType
// refuses - a queue tag that is not queue:"model", a model field that
// cannot be stored by key - for the boot to report with the rest.
func registerJob(job queue.Job) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			if asError, ok := recovered.(error); ok {
				err = fmt.Errorf("WithJobs: %w", asError)
				return
			}
			err = fmt.Errorf("WithJobs: %v", recovered)
		}
	}()
	queue.RegisterJobType(job)
	return nil
}

// tracer runs the WithTracing setup, binds the provider it returns for
// queue:work and the console, and flushes it when the application
// terminates.
func (b *Builder) tracer(app *foundation.Application) trace.TracerProvider {
	if b.tracing == nil {
		return nil
	}
	provider, err := b.tracing(app)
	if err != nil {
		panic("genesys: WithTracing: " + err.Error())
	}
	if provider == nil {
		return nil
	}
	if err := app.Instance(container.GetTypeName(reflect.TypeFor[trace.TracerProvider]()), provider); err != nil {
		panic("genesys: WithTracing: " + err.Error())
	}
	if flusher, ok := provider.(interface{ Shutdown(context.Context) error }); ok {
		app.TerminatingContext(func(ctx context.Context, _ contracts.Application) {
			// Background work still running would lose the spans it ends
			// after the provider shuts down. Both stay within the
			// shutdown's deadline, and the flush within 5s of it.
			http.WaitForBackground(ctx, app)
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			if err := flusher.Shutdown(ctx); err != nil {
				app.GetLogger().Error("Flushing traces failed", "error", err.Error())
			}
		})
	}
	return provider
}

// providerList is every provider Create registers, in order: the
// framework's, with any the application configured in their place, then
// the application's own, then those that read what the application
// defines - its schedule, seeders and migrations.
func (b *Builder) providerList() []contracts.ServiceProvider {
	own := append([]contracts.ServiceProvider(nil), b.providers...)

	// take returns the application's instance of the provider's type when
	// it passed one - removing it from its own list, so it registers once,
	// in the framework's slot - and the default otherwise.
	take := func(fallback contracts.ServiceProvider) contracts.ServiceProvider {
		want := reflect.TypeOf(fallback)
		for i, provider := range own {
			if reflect.TypeOf(provider) == want {
				own = append(own[:i], own[i+1:]...)
				return provider
			}
		}
		return fallback
	}

	list := []contracts.ServiceProvider{
		// First, so a misconfigured section stops the boot before any
		// provider has started something on its behalf.
		&configProvider{sections: slices.Clone(b.config)},
		take(&providers.AppServiceProvider{}),
		take(&providers.LogServiceProvider{}),
		take(&providers.ValidationServiceProvider{}),
		take(&providers.SessionServiceProvider{}),
		take(&providers.DatabaseServiceProvider{}),
		take(&providers.FilesystemServiceProvider{}),
		take(&providers.CacheServiceProvider{}),
		take(&providers.QueueServiceProvider{}),
		take(&providers.EventServiceProvider{}),
		take(&providers.EncryptionServiceProvider{}),
		take(&providers.ViewServiceProvider{}),
		take(&providers.MailServiceProvider{}),
		take(&providers.NotificationServiceProvider{}),
		take(&providers.LangServiceProvider{}),
		take(&providers.AuthServiceProvider{UserProvider: b.userProvider}),
		&policyProvider{policies: slices.Clone(b.policies)},
	}

	scheduled := b.schedule
	seeders := b.seeders
	tail := []contracts.ServiceProvider{
		take(&providers.ScheduleServiceProvider{Define: func(s *schedule.Schedule) {
			for _, fn := range scheduled {
				fn(s)
			}
		}}),
		take(&providers.SeedServiceProvider{Define: func(r *seed.Runner) {
			for _, fn := range seeders {
				fn(r)
			}
		}}),
		take(&providers.MigrationServiceProvider{
			BeforeAllMigrations: b.beforeMigrations,
			Migrations:          b.migrations,
		}),
	}

	list = append(list, own...)
	return append(list, tail...)
}

// consoleNames settles the CLI's name and descriptions, defaulting the
// name to the application directory's.
func (b *Builder) consoleNames(app *foundation.Application) (name, short, long string) {
	name = b.name
	if name == "" {
		if abs, err := filepath.Abs(app.BasePath()); err == nil {
			name = strings.ToLower(filepath.Base(abs))
		}
	}
	if name == "" || name == "." || name == string(filepath.Separator) {
		name = "app"
	}
	return name, b.short, b.long
}

// Run boots the application and hands the command line to its console
// kernel - `serve`, `migrate`, `queue:work` and the rest - exiting
// non-zero when either fails. It is the whole of a main function:
//
//	func main() {
//	    genesys.Run(bootstrap.App())
//	}
func Run(app *foundation.Application) {
	if err := run(app); err != nil {
		// A command's error the console kernel has printed already.
		var reported *printedError
		if !errors.As(err, &reported) {
			fmt.Fprintln(os.Stderr, err)
		}
		os.Exit(1)
	}
}

// run is Run without the exit, so it can be tested.
func run(app *foundation.Application) error {
	if err := app.Boot(); err != nil {
		return err
	}

	kernel, err := container.Resolve[*console.Kernel](app)
	if err != nil {
		return fmt.Errorf("no console kernel: configure the application with genesys.Configure: %w", err)
	}
	if err := kernel.Run(); err != nil {
		return &printedError{err}
	}
	return nil
}

// printedError is a command's error the console kernel has printed, so
// Run does not print it a second time.
type printedError struct{ err error }

func (e *printedError) Error() string { return e.err.Error() }

func (e *printedError) Unwrap() error { return e.err }

// policyProvider registers the WithPolicies bindings on the gate as soon
// as the auth provider has made it, so every provider's Boot sees them;
// anything wrong is reported when it boots, which stops the application.
type policyProvider struct {
	policies []auth.PolicyBinding
	err      error
}

func (p *policyProvider) Register(app contracts.Application) error {
	if len(p.policies) == 0 {
		return nil
	}
	gate, err := container.Resolve[*auth.Gate](app)
	if err != nil {
		p.err = fmt.Errorf("genesys: WithPolicies needs the gate, but none is registered: %w", err)
		return nil
	}
	var problems []error
	for _, policy := range p.policies {
		if err := policy.Register(gate); err != nil {
			problems = append(problems, err)
		}
	}
	p.err = errors.Join(problems...)
	return nil
}

func (p *policyProvider) Boot(contracts.Application) error { return p.err }

func (p *policyProvider) Provides() []string { return nil }

// configProvider binds the WithConfig sections. They are read when it
// registers, so other providers can resolve them; anything wrong is
// reported when it boots, which stops the application.
type configProvider struct {
	sections []config.Binding
	err      error
}

func (p *configProvider) Register(app contracts.Application) error {
	var problems []error
	for _, section := range p.sections {
		if err := section.Bind(app); err != nil {
			problems = append(problems, err)
		}
	}
	p.err = errors.Join(problems...)
	return nil
}

func (p *configProvider) Boot(contracts.Application) error { return p.err }

func (p *configProvider) Provides() []string { return nil }

// registrationFailures carries the providers that failed to register in
// Create - which cannot return an error - to Boot, which stops the
// application with them, as it does for a provider that fails to boot.
// It registers first, so it boots before a provider whose Register
// failed half-way would boot on what it left behind.
type registrationFailures struct {
	errs []error
}

func (f *registrationFailures) add(err error) {
	if err != nil {
		f.errs = append(f.errs, err)
	}
}

func (f *registrationFailures) any() bool { return len(f.errs) > 0 }

func (f *registrationFailures) Register(contracts.Application) error { return nil }

func (f *registrationFailures) Boot(contracts.Application) error { return errors.Join(f.errs...) }

func (f *registrationFailures) Provides() []string { return nil }
