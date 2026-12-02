# Getting Started

## Installation

```bash
go install github.com/genesysflow/go-genesys/cmd/genesys@latest
genesys new myapp
cd myapp
go mod tidy
go run . key:generate
go run . serve
```

## Configuring the application

`bootstrap/app.go` configures the whole application with one fluent
builder - Laravel 11's `bootstrap/app.php`, and laravel-rust's
`Application::configure()`:

```go
func App(basePath ...string) *foundation.Application {
    return genesys.Configure(basePath...).
        WithName("myapp", "My application").
        WithProviders(&providers.AppServiceProvider{}).
        WithAuth(auth.NewORMUserProvider[models.User]()).
        WithRouting(func(routing *genesys.Routing) {
            routing.Web(routes.Web).
                API(routes.API).
                Health("/up")
        }).
        WithMiddleware(func(middleware *genesys.Middleware) {
            middleware.ValidateCSRFTokens()
        }).
        WithServer(func(server *http.KernelConfig) {
            server.BodyLimit = 32 * 1024 * 1024
        }).
        WithSchedule(func(s *schedule.Schedule) {
            s.Call(tasks.PruneDrafts).DailyAt("03:00")
        }).
        WithSeeders(func(r *seed.Runner) {
            r.AddFunc("users", seeders.SeedUsers)
        }).
        WithMigrations(
            &m.CreateUsersTable{},
            // DO NOT DELETE: Add new migrations here
        ).
        WithCommands(console.SyncOrders()).
        Create()
}
```

and `main.go` hands it the command line:

```go
func main() {
    genesys.Run(bootstrap.App())
}
```

| Method | Does |
|---|---|
| `WithProviders(...)` | Registers your providers after the framework's. A configured framework provider (`&providers.DatabaseServiceProvider{Config: cfg}`) replaces its default. |
| `WithAuth(users)` | Turns on the `web` session guard (and the `api` token guard) over your user model. |
| `WithRouting(fn)` | `Web` routes run the web middleware group; `API` routes run the api group under `/api` (`APIPrefix` moves it); `Health` adds Laravel's `/up`; `Then` gets the bare router. |
| `WithMiddleware(fn)` | `Append`/`Prepend`/`Use` shape the global stack; `Web`/`API` add to the groups; `ValidateCSRFTokens` protects forms; `CORS(config)` replaces the api group's cross-origin policy (any origin, no credentials, by default) and `WithoutCORS()` removes it; `PreRouting` runs before the router matches (`middleware.MethodOverride()`). |
| `WithServer(fn)` | HTTP server settings, starting from `http.DefaultKernelConfig()`. |
| `WithSchedule`, `WithSeeders`, `WithMigrations`, `BeforeMigrations` | What `schedule:*`, `db:seed` and `migrate` run. `make:migration` adds to the `WithMigrations` list for you. |
| `WithCommands(...)`, `WithCobra(fn)` | Your console commands: `cli.Command` values, or raw Cobra commands. |
| `WithName(name, short, long)` | The CLI's name and `--help` text; the name defaults to the directory's. |
| `Booted(fn)` | Runs once every provider has booted. |

By default every request gets a request ID, is logged, recovers from
panics and honours maintenance mode, and the api group answers
cross-origin requests.

## Application lifecycle

A Go-Genesys application follows Laravel's lifecycle:

1. **Create** the application: `Create()` makes it and registers the service providers; each provider's `Register` binds services into the container
2. **Boot**: `app.Boot()` runs every provider's `Boot` after all registrations
3. **Serve**: the HTTP kernel (or console kernel) takes over - `genesys.Run` does both

The builder is a convenience, not a requirement. Registering providers
by hand still works, for an application that wants full control:

```go
app := foundation.New()

app.Register(&providers.AppServiceProvider{})
app.Register(&providers.LogServiceProvider{})
app.Register(&providers.DatabaseServiceProvider{})

app.Boot()
```

## Project structure

```
myapp/
├── app/
│   ├── controllers/
│   ├── models/
│   ├── jobs/
│   ├── events/ listeners/ policies/ requests/
│   └── providers/
├── bootstrap/app.go        # application wiring
├── config/                 # YAML config with ${ENV:-default} interpolation
├── database/
│   ├── migrations/
│   └── seeders/
├── lang/                   # translations (en/messages.yaml, ...)
├── resources/views/        # templates
├── routes/                 # web.go, api.go
├── storage/                # cache, logs, sessions
└── main.go
```

## Service container

```go
// Bind
app.Singleton("myservice", func() *MyService { return NewMyService() })
app.InstanceType(myService)              // bind by type

// Resolve
svc := container.MustResolve[*MyService](app)
svc, err := container.Resolve[*MyService](app)
```

## Writing a provider

```go
type BillingServiceProvider struct {
    providers.BaseProvider
}

func (p *BillingServiceProvider) Register(app contracts.Application) error {
    app.InstanceType(billing.NewGateway())
    return nil
}

func (p *BillingServiceProvider) Boot(app contracts.Application) error {
    return nil // runs after all providers are registered
}
```

## Validating Configuration at Boot

Fail fast on missing configuration instead of at first use:

```go
config.MustValidate(cfg,
    "app.key",
    "database.default",
    "mail.from_address",
)
```

All missing keys are reported together; empty strings count as missing.

## Typed configuration

Rather than repeating `"app.url"` wherever the value is read, read a
section into a struct once, at boot:

```go
// app/settings/app.go
type App struct {
    Name  string        `config:"name,required"`
    URL   string        `config:"url,required"`
    Debug bool          `config:"debug"`
    Grace time.Duration `config:"grace" default:"30s"`
    From  string        `config:"from" env:"MAIL_FROM"`
}

// bootstrap/app.go
genesys.Configure().WithConfig(config.Bind[settings.App]("app"))

// anywhere with the application
app := container.MustResolve[*settings.App](application)
```

Fields read the key their `config` tag names, or their name in
snake_case; a missing value falls back to the `env` variable, then the
`default`. Values from `${VAR}` arrive as strings and are converted - a
bool, any int or float, a duration (`30s`, or a number of seconds),
`[]string` (a list or `a, b`), `map[string]string`, nested structs. A
`required` key that ends up empty, or a value that does not fit its
field, stops the boot with every problem listed:

```
config: "app" does not fit settings.App:
  app.url: is required
  app.grace: "5 minutes" is not a duration (30s, 5m, or a number of seconds)
```

`config.Section[T](cfg, "app")` reads one without the container. Leave
`app.key` optional in a bound section: `key:generate` has to be able to
run before there is one.
