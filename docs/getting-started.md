# Getting Started

## Installation

```bash
go install github.com/genesysflow/go-genesys/cmd/genesys@latest
genesys new myapp
cd myapp
go mod tidy
go run . migrate
go run . serve
```

`genesys new` writes `.env` with a fresh `APP_KEY`, so the encrypter
and CSRF protection are on from the first request (`genesys
key:generate` replaces the key). From then on, generate code with
the same binary, from anywhere inside the project:

```bash
genesys make:model Post -m      # model, descriptors and a create_posts_table migration
genesys make:controller PostController -r
genesys make:auth               # login, registration and password reset, wired in
go run . migrate
```

`genesys make:*` does not compile the application, so it keeps working
while the code does not build. See [Console](console.md#generators) for
every generator.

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
| `WithAuth(users)` | Turns on the `web` session guard (and the `api` token guard, and the `sanctum` personal access token guard once there is a database) over your user model. The names are `auth.GuardWeb`, `auth.GuardAPI`, `auth.GuardSanctum`. |
| `WithPolicies(...)` | Binds each policy to its model: `auth.PolicyFor[models.Post](&policies.PostPolicy{})`. A policy bound to the wrong model stops the boot. |
| `WithRouting(fn)` | `Web` routes run the web middleware group; `API` routes run the api group under `/api` (`APIPrefix` moves it); `Health` adds Laravel's `/up`; `Then` gets the bare router. |
| `WithMiddleware(fn)` | `Append`/`Prepend`/`Use` shape the global stack; `Web`/`API` add to the groups; `ValidateCSRFTokens` protects forms; `CORS(config)` replaces the api group's cross-origin policy (any origin, no credentials, by default) and `WithoutCORS()` removes it; `PreRouting` runs before the router matches (`middleware.MethodOverride()`). |
| `WithServer(fn)` | HTTP server settings, starting from `http.DefaultKernelConfig()`. |
| `WithSchedule`, `WithSeeders`, `WithMigrations`, `BeforeMigrations` | What `schedule:*`, `db:seed` and `migrate` run. `make:migration` adds to the `WithMigrations` list for you. A scheduled task that could never run (an invalid cron, time or timezone) stops the boot; tasks reach the application through `s.App()`. |
| `WithCommands(...)`, `WithCobra(fn)` | Your console commands: `cli.Command` values, or raw Cobra commands. |
| `WithName(name, short, long)` | The CLI's name and `--help` text; the name defaults to the directory's. |
| `Booted(fn)` | Runs once every provider has booted. |
| `WithTracing(otlp.FromEnv)` | OpenTelemetry tracing: a span per request, query, outgoing call, job and command, exported while `OTEL_EXPORTER_OTLP_ENDPOINT` is set. See [Tracing](#tracing). |

By default every request gets a request ID, is logged, recovers from
panics and honours maintenance mode, and the api group answers
cross-origin requests.

## Tracing

```go
import "github.com/genesysflow/go-genesys/telemetry/otlp"

genesys.Configure(basePath).
    WithTracing(otlp.FromEnv).
    // ...
```

```bash
OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:4318
OTEL_SERVICE_NAME=blog   # defaults to app.name
```

Each request is a span named after its route, continuing the caller's
`traceparent`. A request no route or `Fallback` matches gets Fiber's 404
without a span. Work done with the request's context becomes its
children: queries (`database.Context(ctx.Context())`), outgoing calls
(`client.New().WithContext(...)`, which pass `traceparent` on), and
jobs dispatched with `queue.Dispatch(ctx.Context(), ...)`. A worker
running such a job later continues the request's trace. Console
commands get a span each, except the long-running `serve`, `queue:work`
and `schedule:work`: their requests and jobs are traced one by one
(scheduled tasks are not traced yet).

No endpoint, no tracing: the same build runs with and without a
collector. Any `trace.TracerProvider` works in place of `otlp.FromEnv`.
None is installed globally. Spans record SQL statements but not their
bound values (a literal written into raw SQL is part of the statement),
a failed statement by its error's type rather than the driver's message,
and URL paths but not query strings or bodies.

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
├── config/                 # YAML config with ${ENV:-default} interpolation:
│                           #   app, database, session, logging, filesystem,
│                           #   queue, cache, mail
├── database/
│   ├── migrations/         # registered in WithMigrations, bootstrap/app.go
│   ├── schema/             # schema.sql, dumped by migrate
│   └── seeders/
├── lang/                   # translations (en/messages.yaml, ...)
├── resources/views/        # templates
├── routes/                 # web.go, api.go
├── storage/                # cache, logs, sessions (and the SQLite database)
├── tests/                  # app_test.go: boots the app with apptest.Boot
├── .env                    # APP_KEY, LOG_LEVEL, drivers; .env.example is committed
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

The framework's own sections are checked the same way. A driver, store,
disk, channel or level that does not exist stops the boot with the value
and the valid ones, rather than quietly running as something else:

| Section | Checked |
|---|---|
| `cache` | each store's `driver:` (`memory`, `file`, `redis`), and that `default:` names a store |
| `filesystem` | each disk's `driver:` (`local`, `s3`, or one added with `Extend`), and that `default:` names a disk |
| `logging` | that `default:` names a channel, its `driver:` (`console`, `file`, `json`), `level:`, and that a file channel's file opens |
| `mail` | `driver:` (`smtp`, `ses`, `resend`, `log`, `array`), and smtp's `encryption:` (`tls`, `starttls`, `none`) |
| `queue` | `default:` and each connection's `driver:` - see [Queues](queue.md#connections) |
| `session` | `driver:` (`memory`, `file`, `database`, `redis`), and that the `files` directory can be made |

A section that is not there at all gets the documented default. Cache
stores and filesystem disks are checked once every provider has booted,
so a store or a driver an application provider adds counts. Names are
checked, not connections: a redis that is down still fails on first use.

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
