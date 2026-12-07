# Changelog

All notable changes to Go-Genesys are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/); versions follow SemVer.

## [Unreleased]

## [1.8.0] - 2026-12-07

We built three applications on the framework: a server-rendered task tracker, a token-authenticated JSON API and a background-heavy uptime monitor. This release fixes what got in their way. Most of it is mistakes that went unnoticed until a request hit them, and that now stop the build, the boot or `genesys vet`.

### Upgrading

- **SQLite quotes identifiers with backticks.** A misspelt column is now an error (`no such column`) instead of SQLite's legacy fallback to a string literal, which returned empty results without complaint. Raw SQL you wrote is untouched. `_dqs=0` is available as an opt-in for databases without legacy views or triggers.
- **SQLite stores times natively, in UTC** (`2026-12-03 23:30:00+00:00`), so `date()` and time comparisons work. Rows written in the old `time.String()` form still read back, but SQL still compares them as old-format text: an equality `Where` on one stops matching, and `date()`, ranges and cursor pagination can misplace them. Convert an existing database with the one-line `UPDATE` in `docs/database.md`, or keep the old format with `?_time_format=&_timezone=` in the DSN.
- **More mistakes stop the boot:**
  - a `queue.yaml` whose `default:` is missing or names no connection
  - an unknown queue driver
  - an invalid cron expression, `DailyAt`, or timezone
  - a policy registered for the wrong model
  - a relation `fk:`/`ok:`/`sk:` that is not a column
  - a route file that fails while `serve` registers it
- **A provider whose `Register` fails stops the boot**, instead of being logged.
- **Configuration and route mistakes that now stop the boot:**
  - an unknown cache, filesystem, mail, session or log driver (the error lists the valid ones)
  - an smtp encryption other than `tls`, `starttls` or `none`
  - a log channel with no driver, or an unknown `LOG_LEVEL` (the level is now case-insensitive)
  - a log file or session directory that cannot be opened. Each used to fall back silently, to the console or to memory.
  - a duplicate route name. Name API routes with `r.Name("api.")`: the API group adds no name prefix, so a web and an API `Resource` of the same name collide.
  - an unknown guard or `DefaultGuard` named by a route file
  - an unregistered policy guarding a route
  - `middleware.Signed()` without `APP_KEY`
  - a job field tagged anything other than `queue:"model"`
- **A JSON body with a value of the wrong type for a field answers 422**, naming the field in the validation shape. It used to answer 400 without naming it; a body that is not JSON still answers 400.
- **`queue.Dispatch*` facade functions return their error** instead of panicking.
- **The application's own commands now build the HTTP kernel first.** So do `queue:work`, `schedule:*` and `db:seed`, so a mail or view they render can link to routes. A broken route file now fails them too.
- **`LOG_LEVEL` and `LOG_CHANNEL` now reach the request log and the error handler.** They were ignored before.
- **A request that arrives without a session and writes nothing to one gets no session cookie**, and nothing is stored. That covers API routes, `/up` and guest page views.
- **Time-column cursors are encoded with their type.** Cursors issued earlier still work on model queries.
- **`RedirectRoute` returns an error for a missing route parameter** instead of redirecting to `/x/:id`.
- **A `*` in a `Dispatcher.Listen` name is a wildcard pattern.**
- **`cli.Context`'s option and argument readers panic on a name the command does not declare.**
- **JSON error bodies gain a `message` field.** No field is removed.

### Added

- **`testutil/apptest`.** `apptest.Boot(t, bootstrap.App)` boots the application exactly as `serve` does, against a private in-memory database with migrations run. Mail goes to an array mailer and jobs to a memory queue. `HTTP()` and `Browser()` give test clients. New projects and `make:test` use it.
- **`providers.HTTPKernel`**, the one function that builds the HTTP kernel for `serve`, `route:list` and tests. Routes, `{{route}}`, the route facade and `*http.Kernel` now behave the same everywhere.
- **Auth:**
  - `WithPolicies(auth.PolicyFor[models.Post](&PostPolicy{}))` on the builder.
  - `auth.AuthorizedModel[M](ctx, param)`, to reuse the model `auth.Authorize` already loaded.
  - The guard constants `auth.GuardWeb`, `GuardAPI` and `GuardSanctum`.
  - `TestCase.ActingAsToken(user, abilities...)`.
- **Signed URLs:**
  - With `APP_KEY` set, a `*urlsign.Signer` is bound in the container, with a `facades/urlsign` facade.
  - `SignedURL` and `TemporarySignedURL` on the router, the context and the route facade sign a named route under `app.url`.
  - `middleware.Signed()` validates them.
- **Throttle:**
  - `middleware.Throttle` uses the default cache store when `ThrottleConfig.Store` is nil (it used to panic).
  - A store failure is logged, and `FailClosed` turns it into an error instead of letting the request through.
- **Validation rules:** `rule.Date(layout)`, `rule.After` and `rule.Before`.
- **`foundation.Application.AfterBoot`**, for checks that need every provider booted.
- **Checked URLs:** `route.URLFor` and `ctx.URLFor` return an error for an unknown route or a missing parameter.
- **`Router.ResourceParam(name, param, controller)` and `APIResourceParam`:** resource routes with a named parameter (`/posts/{post}`) that `BindModel` can read. The generated resource controllers use them.
- **Events:**
  - Wildcard listeners: `Listen("monitor.*")`.
  - `AssertDispatchedEvent`/`DispatchedOfType` accept any event type.
  - New `AssertNotDispatchedEvent[T]` and `AssertDispatchedEventCount[T]`.
- **Notifications:**
  - `notify.Fake(t)` / `Manager.Fake()` install the fake behind the facade.
  - `notifications.CreateNotificationsTable` / `DropNotificationsTable` migration helpers.
  - Feeds are kept apart by `notifiable_type` when the table has that column.
- **HTTP client fakes:** `client.FakeAll(t)` fakes every outgoing request for one test, and `client.FakeContext(ctx, fake)` scopes a fake to a context.
- **Queue:**
  - `queue:work` prints a line per job (`--quiet` silences it).
  - `Worker.OnJob` reports each job's outcome.
- **Scheduling:**
  - `Schedule.App()`, so a scheduled task can reach the container.
  - `schedule:list` shows an invalid task as `INVALID`.
- **Schema and query builder:**
  - Schema column types `Date`, `JSON`, `UUID` and `Enum`.
  - `GroupByRaw` and `OrHavingRaw`.
  - Page-link helpers on every paginator: `HasMorePages`, `NextPageURL`, `PreviousPageURL`, `Window` and the rest.
  - `query.ErrMalformedCursor`; a malformed cursor answers 400.
- **`genesys` CLI:**
  - The `genesys` binary runs every `make:*` generator without compiling the application, so generators still work while the app does not build.
  - `genesys key:generate` runs from anywhere inside the project.
- **`genesys vet` checks:**
  - config keys and route names read through the facades
  - route parameters passed to URL helpers
  - template partials, components and `{{config}}` keys, and the layout named in `config/view.yaml`
  - `BindModel`/`BindModelBy` parameters and columns, and `auth.Authorize` columns, including inside small helper closures
  - duplicate route names
  - `db.Table(...)` columns and columns inside `WhereHas` closures
  - `rel:` keys, and `pivot:` tables when the migrations name them literally
  - config sections and `config:"..."` tags against the YAML
  - cron, `DailyAt` and timezone literals
  - `Listen` event names
  - `c.Option`/`c.Argument` names against the command's declarations
  - `route.URLFor`, `ctx.URLFor`, `RedirectRoute`, `SignedURL` and `auth.AuthorizedModel`
  - validation rule names in `validate:` tags and `rule.Custom`
  - gate ability strings against the policy registered for the model
  - `ctx.Param` names against the routes the handler serves

  vet now prints paths relative to where it runs.

### Changed

- **Generators:**
  - `make:migration` infers the table (`create_users_table` → `users`; `add_x_to_users_table` → `Table("users")`). It also takes `--create`/`--table`, and stamps migrations strictly increasing.
  - `make:policy`, `make:factory` and `make:resource` take `--model` and reference the real model, so a second one compiles.
  - `make:controller -r` writes an HTML resource controller, and `--api` a JSON one; both use `BindModel` and `ValidateRequest`.
  - `make:model` takes `-m -f -c -s -p -r -a`.
  - `make:request` writes typed rules.
  - `make:enum --values=a,b` writes `Values()`/`IsValid()`.
  - `make:command` writes a `cli.Command` with a colon name for `WithCommands`.
  - `make:job` and `make:notification` keep the name you gave them.
  - `make:test` writes an apptest test.
- **`make:auth`:**
  - It generates the User model, the users and password-reset migrations, the view config and a layout.
  - Its wiring compiles.
  - Registration keeps the name and rejects a duplicate email.
  - "Remember me" works.
  - Its templates link by route name.
- **`genesys new`:**
  - It adds `config/queue.yaml`, `cache.yaml` and `mail.yaml`, `database/schema/`, and `tests/app_test.go`, and sets `APP_KEY`.
  - Its `.gitignore` covers the SQLite database.
  - `genesys upgrade` adds missing scaffold files to existing projects and never overwrites.
- **`serve` and the console:**
  - `serve` defaults its port from `PORT` (including `.env`).
  - A failed command prints its error once, without the usage text.
- **Debug pages:** they carry a stack trace only for server errors.
- **The "CSRF protection is off" warning** is logged once, on the first web request, rather than by every console command.
- **Test output:** `AssertSee` failures show the page's content, not its first 200 bytes.
- **SQLite connections:** they get a 5-second `busy_timeout`, and `foreign_keys` on every pooled connection.
- **Same-second migrations:** they run in `WithMigrations` order.
- **The scheduler's cache store:** it uses the configured store. It used to build a memory store before the cache was configured.
- **Example application:** it registers its policy with `WithPolicies`. Its auth flow now matches `make:auth`: it stores the registered name, rejects a duplicate email, and honours remember-me.

### Fixed

- **Application providers:** an application's `providers.AppServiceProvider` (the one `genesys new` scaffolds) never had its `Boot` called, because the framework's provider of the same printed name had already booted.
- **`serve` and broken route files:** `serve` started with routes missing when a route file failed to register (a template route typo, an unknown middleware, a bad `auth.Authorize`). It now refuses to start, as `route:list` already did.
- **Eager loading:** `With()` loaded nothing for a relation whose key is nullable (`*int64`, `sql.NullInt64`).
- **Invalid schedules:** a task with an invalid schedule was listed as `* * * * *` and never ran.
- **Missing or misspelt queue configuration:** it ran every job inline in the dispatching process.
- **`ActingAs`:**
  - It did not get past `auth.Authenticated`.
  - It authenticated every other client on the same kernel too.
- **Cursor pagination on SQLite time columns:** it compared the cursor's text with the stored text and skipped or repeated rows.
- **`hash.SetDefaultCost`:** it is now safe to call while hashing.
- **Views with no router bound:** `{{route}}` silently rendered `""`. It is now an error.
- **Documentation:**
  - `HandleContext` does not replace `Handle`.
  - Personal access tokens use the `sanctum` guard, not `api`.
  - Builder applications register commands with `WithCommands`.

## [1.7.0] - 2026-12-04

### Added

- **`genesys.Configure()`, a Laravel 11-style application builder.** A
  new root package configures the whole application in one chain, the
  way `bootstrap/app.php` does, and laravel-rust's
  `Application::configure()`:
  `genesys.Configure(basePath).WithProviders(...).WithAuth(users)
  .WithRouting(...).WithMiddleware(...).WithMigrations(...).Create()`,
  with `main` reduced to `genesys.Run(bootstrap.App())`. `Create`
  registers the framework's providers (a configured one passed to
  `WithProviders` replaces its default), then the application's, and
  binds routes, middleware and server settings where `serve` and the
  test helpers already look, so existing harnesses keep working.
- **Web and api route groups.** `WithRouting` takes `Web(routes.Web)`
  and `API(routes.API)`: web routes run the web middleware group, API
  routes run the api group (CORS by default) mounted under `/api`
  (`APIPrefix` moves it). `Health("/up")` adds Laravel's health route and
  `Then` registers routes on the bare router.
- **`WithMiddleware`** shapes the global stack (`Append`, `Prepend`,
  `Use`) and the groups (`Web`, `API`), registers pre-routing handlers
  (`PreRouting(middleware.MethodOverride())`), and turns on CSRF
  protection for the web group with `ValidateCSRFTokens(except...)`,
  keyed from `APP_KEY`. The api group's CORS policy is replaced with
  `CORS(config)` or removed with `WithoutCORS()`, and its preflights are
  answered even for routes that declare no `OPTIONS` handler.
- **Laravel-style route registration.** `r.Get`, `r.Post`, `r.Put`,
  `r.Patch`, `r.Delete`, `r.Options` and `r.Head`; `{param}` and
  `{param?}` placeholders alongside `:param`; and fluent groups -
  `r.Prefix("/admin").Name("admin.").Middleware(auth).Group(fn)` - whose
  name prefix applies to every route named inside. The upper-case
  `GET`/`POST`/... and `Group(prefix, fn, middleware...)` are unchanged.
- **Route guards that name policy methods, not strings.**
  `auth.Authorize((*policies.PostPolicy).Update, "post")` guards a route
  with the policy method itself - a misspelt ability does not compile -
  and resolves the gate from the application. `AuthorizeAny`, and
  `Allows`, `AllowsAny` and `Ensure` for handlers, work the same way.
  `auth.Authenticated`, `auth.Guest`, `auth.ResolveUsers` and
  `auth.ShareGate` find the guard and gate themselves. A policy that is
  not the model's, an unknown guard, or a route missing the parameter the
  guard binds is a 500 naming the mistake rather than a 403 or 404.
- **Template route names are checked at boot.** With `genesys.Configure`,
  every literal name a template passes to `route` is checked against the
  registered routes, and the application refuses to start, listing each
  missing one. `Router.URLFor` returns why a URL cannot be built;
  `view.Names` lists views without loading them.
- **Typed configuration.** `config.Section[T](cfg, "app")` reads a
  section into a struct (`config:"url,required"`, `default:"30s"`,
  `env:"APP_URL"` tags), converting the strings `${VAR}` produces and
  reporting every missing or malformed value at once.
  `WithConfig(config.Bind[settings.App]("app"))` binds it in the
  container and stops the boot when it does not fit.
- **Typed validation rules.** `validation.Field(&r.Title, rule.Required(),
  rule.Between(3, 120))` names fields by pointer and rules by function;
  a form request returns them as `Rules() validation.Rules`. They compile
  to the validator's own tags, so messages and the 422 body are
  unchanged, and `rule.Unique(models.Posts, models.Posts.Slug).Ignore(v)`
  escapes the ignored value, which a rule string could not.
- **Table descriptors.** `genesys models` generates `tables_gen.go` beside
  the models: `models.Posts.Query().Where(models.Posts.Slug, s).With(models.Posts.Author)`,
  with every column and relation a field the compiler checks.
  `database.TableFor[T]` checks a model's `rel` and `db` tags when the
  program starts. `--check` fails on a stale file; `make:model`
  regenerates it.
- **Jobs and listeners by type.** `WithJobs(&jobs.PublishPost{})`
  registers queued jobs, with or without a `JobName`
  (`queue.RegisterJobType` outside the builder), and `WithEvents(func(d *events.Dispatcher) {
  events.Listen(d, listeners.QueuePublishing) })` registers listeners in
  one place.
- **`genesys vet`** checks route, view, relation, column and config
  names, and `auth.Authorize` route parameters, that are spelled as
  strings, reporting only what it can prove. An application that does
  not compile, or whose dependencies the go command cannot resolve, is
  an error rather than a clean report. It adds
  `golang.org/x/tools` as a dependency of the CLI (no runtime package
  imports it).
- **Context through the framework.** A request's context
  (`ctx.Context()`) now reaches the work it starts, so a deadline
  (`middleware.Timeout`, a job's `Timeout`) stops it:
  - **ORM:** `database.Context(ctx)` in place of a `*TxScope`, and
    `ModelQuery.WithContext`/`Builder.WithContext`. Eager loads, chunks,
    pivots and writes all inherit the context.
  - **Transactions:** `database.InTransaction(ctx, fn)`
    (`InTransactionOn` for a named connection) carries its transaction in
    the context, so every query made with that context joins it. A nested
    call joins the outer transaction.
  - **HTTP client:** `client.New().WithContext(ctx)`; a retry stops
    waiting when the context ends.
  - **Queue:** `queue.Dispatch(ctx, q, job)`/`DispatchLater`, and jobs
    implementing `HandleContext(ctx)`. A chain whose first link, or a
    batch member, is given a context with `queue.WithContext` runs under
    it. `queue:work` stops taking jobs on shutdown without cancelling the
    ones in flight.
- **OpenTelemetry tracing.** `WithTracing(otlp.FromEnv)` traces:
  - every request that reaches a route or a `Fallback`: a server span
    named after the route, continuing an incoming `traceparent`;
  - its queries, outgoing HTTP calls (which carry `traceparent` on) and
    jobs;
  - each job `queue:work` runs, as a child of the request that
    dispatched it;
  - each console command.
  `telemetry/otlp` exports over OTLP/HTTP from the standard `OTEL_*`
  variables and stays off while no endpoint is set. The core packages use
  only the OpenTelemetry API, and no global provider is installed. Spans
  record SQL statements but not their bound values (a literal written
  into raw SQL is part of the statement), a failed statement by its
  error's type rather than the driver's message, and an outgoing call's
  host and path but not its query string, which is also cut from any
  error naming the URL that reaches a span, the request's included
  (`telemetry.Redact`). A browser's validation failure is recorded with the
  redirect it gets: `middleware.Trace` renders it, through the newly
  exported `http.PresentValidationFailure`, so middleware outside `Trace`
  sees the response rather than the error.
  `middleware.Trace(provider)` traces a router built without the builder.
- **`validation.Sometimes[T]`** tells a field a PATCH left out from one
  sent empty or `null`: typed rules run only on a field that was sent.
  It binds from JSON, forms and query strings, pointer types included. A
  `validate` tag on a `Sometimes` field, and a pointer to a `Sometimes`,
  are refused, since neither can tell the difference.
- **Queued jobs store models by key.** A job field tagged
  `queue:"model"` is serialized as the model's primary key and reloaded
  when the job runs, the way Laravel's `SerializesModels` does. A model
  deleted in between fails the job (or chain link) at once; a failed
  lookup is retried. Lookups run within the job's timeout, a budget of
  their own before the handler's. Payloads holding the whole model still
  load. A misplaced tag - on a field that is not a named pointer to a
  model, inside an embedded struct, in a job with its own `MarshalJSON`,
  with a JSON name `encoding/json` would ignore or another field shares,
  or on a model whose key encodes as a JSON object - panics at
  `RegisterJob`. Keys come back as the model's
  key type, so binary and UUID keys find their rows.
- **`clock`**: `clock.Now()` is the time the framework reads for
  timestamps, cache expiries, signed URLs, sessions, tokens and delayed
  jobs. `clock.Freeze(t)` stops it for a test, and `Travel`/`TravelTo`
  move it.
- **`task.Run(ctx, fns...)`** runs functions concurrently. The first
  error cancels the rest, and a panic comes back as a `*task.PanicError`.
  **`ctx.Background(fn)`** runs work once the handler has returned,
  without holding up the response (it may start before the client has
  received it), on a context that outlives the request, traced as a span of its own. The
  application waits for it (`http.BackgroundGrace`, 30s) when it
  terminates, before it flushes its traces;
  `http.WaitForBackground(ctx, app)` waits for it elsewhere.
- **`foundation.Application.TerminatingContext(fn)`** registers a
  termination callback that receives the shutdown's context, for work
  that must finish within its deadline. Flushing traces uses it.
- **SES and Resend mail drivers.** `driver: ses` sends raw MIME through
  Amazon SES v2 with the standard AWS configuration (`mail.ses_region`
  optional). `driver: resend` posts to Resend's API with
  `mail.resend_key`. Both are also available directly as
  `mail.NewSESMailer` and `mail.NewResendMailer`. This adds
  `github.com/aws/aws-sdk-go-v2/service/sesv2` as a dependency.
- **`genesys new` writes `AGENTS.md`**, with notes for coding agents:
  the project's commands, its conventions and its layout.

### Changed

- **`genesys new` scaffolds onto the builder.** `bootstrap/app.go` is one
  `genesys.Configure(...)` chain, `main.go` one line, and
  `routes/routes.go` is gone: `routes/web.go` and `routes/api.go` are the
  route files, and API routes are declared without the `/api` prefix.
  `make:migration` still adds to the list after the
  `// DO NOT DELETE: Add new migrations here` marker. Existing
  applications need no change.
- The example application moves onto the builder and the Laravel-style
  routes; its URLs and route names are unchanged, and it gains `/up`.
- **The template `route` helper fails the render for an unknown route**
  or a missing parameter, where it rendered an empty string. A view
  rendered without a router (a mail body in a worker) still gets an empty
  link. `RedirectToRoute` now also refuses a route whose required
  parameter was not given, naming it, where it redirected to a URL with
  the `:param` placeholder left in; values are URL-escaped.
- A panic in the routes callback is returned from `Boot` as an error
  (`routes: ...`) rather than crashing the process.
- The example application uses the typed guards, typed validation,
  table descriptors and a typed `settings.App` section throughout.
- **`middleware.CORS` answers only real preflights itself** - an
  `OPTIONS` request carrying `Origin` and `Access-Control-Request-Method`.
  Any other `OPTIONS` request reaches the route that declares it, where it
  was answered 204 before the route ran.
- **`http.BindModel` and `BindModelBy` run under the request's
  context**, and they now return an error naming the route when it has no
  such parameter, where they answered 404.
- **A graceful shutdown stops the server first.** `serve` now stops
  taking requests and lets those in flight finish, waits for their
  background work, and only then terminates the application, all within
  the one shutdown deadline. It used to terminate the application -
  closing the database, say - while requests were still being served.
- Query listeners now hear of `QueryRowContext` statements, with the
  error a statement failed with at once.
- Timestamps, soft deletes, cache, session and token expiries, signed
  URLs and the queue drivers' delays now read `clock.Now()`, which is the
  real time unless a test freezes it.

## [1.6.0] - 2026-12-04

### Changed

- **Faster queries and model loading.** Compiling a query costs about a
  quarter of what it did (a simple select: 848ns -> 216ns, 21 -> 4
  allocations; a select with joins, grouping and paging: 4.5µs -> 1.3µs,
  94 -> 17). The SQL produced is unchanged byte for byte. Loading models
  is about 30% faster with 60% fewer allocations: columns are matched to
  fields once per result set, rows are decoded straight into the result
  slice, and the dirty-tracking snapshot of a fetched model is a copy of
  the struct instead of a map of every column. `IsDirty` on a fetched model
  drops from 460ns to 160ns.
- `GetOriginal` on a model read from the database builds its map when
  called, so each call returns a new map; changing it no longer changes
  what the model counts as synced. Models just created or updated still
  return the stored map.
- A request's first `ctx.Set` costs one allocation instead of three, and
  `container.Resolve` caches the service name it infers from the type.

### Fixed

- **`Union` with bound values on MySQL and MariaDB.** The unioned query's
  placeholders were rewritten to PostgreSQL's `$N` form on every driver,
  and MySQL rejects them, so a union whose second query had a `Where`
  failed. They stay `?` everywhere but PostgreSQL.

## [1.5.0] - 2026-12-02

### Changed

- Dependencies move to their latest stable releases, among them Fiber
  v3.7.0, gofiber/contrib websocket v1.3.1, fasthttp v1.81.0, go-redis
  v9.24.1, modernc.org/sqlite v1.64.0, the AWS SDK and golang.org/x/*.
  modernc.org/libc and modernc.org/memory stay on the versions
  modernc.org/sqlite v1.64.0 is built against (v1.80.1 and v1.12.1), as
  the sqlite driver requires. The minimum Go version is unchanged at 1.26.
- **Client errors are logged at info level, not error.** A 4xx - a
  404 from a crawler, a 401, a failed validation - was logged by the
  error handler as `ERR Error occurred`, which buried real failures and
  made the error rate meaningless. 4xx responses are now reported at
  info level, so they stay in the default log; 5xx and errors without a
  status stay at error level. Custom reporters (`Handler.AddReporter`)
  still receive every error. Alerting that counts error-level lines will
  see fewer of them.
- **Faster request handling.** The per-request cost of the HTTP layer
  roughly halves (a plain route: 401ns -> 206ns, 7 -> 2 allocations;
  nested groups with middleware: 667ns -> 252ns, 15 -> 3 allocations).
  The context, request and response are allocated together; the
  context's key/value store no longer pays for a `sync.Map` on requests
  that never use it; and a route's middleware stack is assembled once
  and cached instead of on every request. Middleware added after
  registration (`Use`, `Route.Middleware`) still applies to the next
  request.
- **Sessions save faster.** An unchanged session was re-encoded on
  every request because the flash bookkeeping marked it dirty; it now
  writes its stored form back untouched, about 15% off every request
  with a session.
- `genesys new` writes a gofmt-formatted project, and every `make:*`
  generator writes gofmt-formatted Go, so a project's formatting check
  passes on code nobody has edited yet.

### Added

- `errors.StatusCode(err)` reports the HTTP status an error is answered
  with, `errors.ExplicitStatus(err)` the status and message it declares,
  and `errors.AsValidationError(err)` recognises both forms of
  validation failure.
- `make:listener --event <Event>` generates a listener typed on one of
  the application's events.

### Fixed

- Sessions saved before the upgrade keep working. Fiber v3.7.0 stores a
  session under `session:<id>` rather than the bare id, which would have
  signed out every user on deploy. File, database, Redis and custom
  session storages now fall back to the bare id when the new key is
  missing, and only for an entry that decodes as a session. The next save
  moves the session to the new key and removes the old entry, so losing
  the new key later cannot bring the pre-upgrade copy back. Destroying or
  regenerating a session also removes its old entry, first, so a logout
  cannot be undone through that fallback.
- **An error carrying two statuses was answered differently by each
  renderer.** For `errors.BadRequest("bad cursor", fiber.ErrNotFound)`
  the framework error handler answered 404 and the kernel's fallback
  400. Both now answer with the outermost status, the one the handler
  chose.
- **Returning `ctx.Validate`'s error answered 500.** The validator's
  error bag was not recognised as a validation failure, so the
  shortest way to validate in a handler - `return ctx.Validate(&in)` -
  gave the client "Internal Server Error" and dropped the field
  messages. It now renders the 422 envelope for API clients and
  redirects browsers back to the form with errors and input flashed,
  exactly as a form request does.
- **The request log reported 200 for failed requests.** `Logger` read
  the status before the error handler had rendered the error, so a
  handler returning `errors.NotFound()` was logged as `status=200`. It
  now logs the status the error stands for (`errors.StatusCode`): 404
  there, 500 for an error without one. A browser's failed form is
  logged as 422 although it is answered with a redirect back to it.
- **Route middleware could leak between routes.** Routes or groups
  given the same middleware slice shared its backing array, so
  `Route.Middleware()` or `Router.Use()` on one could change what
  another ran. Each route and group now owns its stack.
- **`Session.ID()` was stale after `Regenerate()`.** It returned the ID
  the session was loaded with; it now returns the current one.
- **`genesys new` started projects on v1.2.0 with `go 1.22`.**
  `foundation.Version` had not been bumped since v1.2.0, so new projects
  pinned a release two versions old and `genesys --version` misreported
  itself; the go directive now matches the framework's minimum (1.26).
  A test now holds `foundation.Version` to the newest CHANGELOG release.
- **`make:listener` generated code that did not compile.** It named a
  placeholder `YourEvent` type, which broke the build of the whole
  application until edited. Every Go generator is now compiled in CI,
  not just parsed.
- `make:migration` keeps `bootstrap/app.go` gofmt-formatted, and says
  so when it cannot find the line to register the migration on instead
  of silently leaving it unregistered.
- **Validation errors on form-only structs were filed under the Go field
  name.** A struct tagged `form:"email"` with no `json` tag had its error
  filed under `Email`, so the form looking up `email` never found it.
  The validator now falls back to the `form` name; a `json` name still
  takes priority.
- **The docs ran application commands on the `genesys` binary.** The
  README and guides showed `genesys make:model`, `genesys migrate`,
  `genesys serve` and so on, none of which exist there: `genesys` only
  has `new` and `upgrade`, and the rest run on the application itself
  (`go run . make:model`). `genesys new` and the generated README also
  pointed at `go run main.go`, which prints help rather than serving;
  they now give `go run . key:generate` and `go run . serve`.

## [1.4.0] - 2026-11-05

### Changed

- **Breaking: the HTTP layer runs on Fiber v3 (v3.6.1).** Fiber v2 is
  deprecated upstream. This ships as a minor release on the v1 module
  path, so `go get -u` picks it up; an application that needs Fiber v2
  should stay on v1.3.0. Code that only uses Go-Genesys's own types
  (`*http.Context`, `Request`, `Response`, routers, middleware) needs no
  change. Code that reaches Fiber directly does, because these exported
  signatures now carry Fiber v3 types:
  - `Context.FiberCtx()`, `Request.FiberCtx()`, `Response.FiberCtx()`,
    `NewContext`, `NewRequest` and `NewResponse` take or return
    `fiber.Ctx`, an interface, instead of `*fiber.Ctx`;
  - `Kernel.Fiber()` returns a v3 `*fiber.App`, and `Kernel.UseFiber`,
    `KernelConfig.PreRouting`, `middleware.MethodOverride`,
    `broadcast.Hub.Handler` and the session middleware use v3
    `fiber.Handler`;
  - `session.Manager.Get` and `session.GetFromContext` take `fiber.Ctx`,
    `Manager.Store` returns a v3 `*session.Store`, and
    `session.Config.CustomStorage` is a v3 `fiber.Storage`, which adds
    `GetWithContext`, `SetWithContext`, `DeleteWithContext` and
    `ResetWithContext`. The file, database, Redis and lazy storages
    implement them.

  Fiber's own [v3 migration guide](https://docs.gofiber.io/whats_new)
  covers handlers written against Fiber directly. Behaviour seen by
  clients is kept: redirects still default to 302 (v3 defaults to 303),
  JSON responses still carry `Content-Type: application/json` (v3 adds
  `; charset=utf-8`), and a session still lasts 24 hours in a
  `session_id` cookie when the config leaves those unset (v3 would use
  30 minutes). `Request.Host()`, `FullURL()`, domain routing and the
  same-host check on back-redirects keep the port, which v3's
  `Hostname()` drops; on a non-default port, `RedirectBack` would
  otherwise refuse every same-site referer. Sessions saved under Fiber v2 in file, database or Redis
  storage still load: v3 cannot decode v2's session encoding, so the
  manager converts it on read and the next save stores the new form.
  `Kernel.RunTLS` refuses an empty certificate or key path, since v3's
  `Listen` would otherwise serve plaintext.
- **Go 1.26 is now the minimum version.** Every release of
  `golang.org/x/net` and `golang.org/x/crypto` that carries the fixes
  below requires go >= 1.26.0, so the module's `go` directive moves up
  from 1.25.0. Go 1.25 is no longer supported upstream.
- **Every dependency is on its latest release within its major
  version.** Notable moves: `valyala/fasthttp` v1.73.0 -> v1.77.0, `modernc.org/sqlite` v1.57.0 ->
  v1.61.1, `redis/go-redis/v9` v9.22.0 -> v9.23.0,
  `go-playground/validator/v10` v10.30.3 -> v10.30.6,
  `klauspost/compress` v1.19.2 -> v1.20.3, and the AWS SDK v2 family
  (`service/s3` v1.107.3 -> v1.114.7). `gofiber/websocket/v2` is replaced
  by `gofiber/contrib/v3/websocket` v1.2.12.

### Security

- **`golang.org/x/net` v0.58.0 -> v0.62.0.** Fixes GO-2026-6603,
  GO-2026-6610, GO-2026-6611, GO-2026-6612 and GO-2026-6617 (HTTP/2
  server and transport) and GO-2026-6860 and GO-2026-6866 (`html`
  parser).
- **`golang.org/x/crypto` v0.55.0 -> v0.58.0.** Fixes GO-2026-6354 and
  GO-2026-6355 (`ssh` channel DoS). GO-2026-5932, which marks the
  unmaintained `openpgp` package, is fixed only in an untagged commit so
  far. Go-Genesys does not import `openpgp`.
- `golang.org/x/sys`, `x/term` and `x/text` move to the versions those
  releases require, and `github.com/gabriel-vasile/mimetype` moves off
  the retracted v1.4.15 to v1.4.16.

## [1.3.0] - 2026-10-12

### Added

- **`hash.SetDefaultCost` sets the package-level bcrypt work factor.**
  The cost was fixed at 12, which takes about four seconds per hash
  under the race detector. The example app's test suite, which hashes on
  every factory user and login, hit `go test`'s ten-minute timeout in
  CI. Test binaries can now lower the cost to `bcrypt.MinCost` in
  `TestMain`, and the `auth` and example test suites do so.
- **`cache.WindowCounter`: count a hit in a fixed window in one step.**
  `Hit(key, window)` adds one and returns the count; the first hit
  starts the window and the count ends with it, and a count found with
  no expiry is given one. The memory, file and Redis stores implement
  it (Redis with a script, so the count and its expiry cannot be
  separated).

### Fixed

- **A rate limit no longer locks a key out for good.** `Throttle`
  seeded the counter with `Add` and then counted with `Increment`. When
  the key expired between the two, the increment recreated it with no
  expiry, so the counter grew for as long as the store lived, and once
  it passed `MaxRequests` every request on that key was refused with a
  429 - a whole tenant, where the key is per tenant. `Throttle` now
  counts with `WindowCounter.Hit` wherever the store offers it, which
  every shipped store does, and a counter already stuck that way is
  given a window at its next hit, so it clears within one window of
  the upgrade. A custom store without `Hit` keeps the old pair.

## [1.2.1] - 2026-10-07

### Fixed

- **A database that is not reachable yet at boot is waited for.**
  Opening a connection pinged once, so a new pod whose first TCP
  connections are refused for a second or so - the usual case on a
  cluster whose NetworkPolicy has not caught up with the pod's IP -
  failed its connection, and the application died at boot. The
  initial ping now retries with backoff (200ms, doubling, capped at
  2s) for up to `ConnectionConfig.ConnectRetry`, 15s by default
  (`connect_retry` in `config/database.yaml`: a duration such as
  `"15s"` or a number of seconds; negative disables retries).
  Errors waiting cannot fix - an unknown driver, an unconfigured
  connection - still fail at once. When the budget runs out, the
  error wraps the last ping error and names the attempts - `failed
  to ping database after 15s (11 attempts): dial tcp ...: connect:
  connection refused` - so `Connection.Error()` shows the cause.
  Connections are still opened lazily and a failure is not cached,
  so during a real outage each `Connection()` call waits out the
  budget; `Reconnect` retries the same way. Read replicas are not
  pinged at open and are unchanged.

## [1.2.0] - 2026-08-26

### Added - round 9: method spoofing, pre-routing, and test coverage

An HTML form can only be submitted as GET or POST, so every PUT,
PATCH and DELETE route the framework could register was reachable by
a script and unreachable by the pages the application renders. That
is what most of this round is about; the rest is four packages whose
public surface had never been under test, and what testing them
found.

- **`middleware.MethodOverride()`** honours the `_method` field the
  `method_field` helper already rendered, so a form's POST is
  dispatched as the verb it declares. The rules are narrow on
  purpose, because this is a request-forging surface: only a POST is
  rewritten, so a link, a prefetch or a crawler can never delete
  anything; only to a verb `view.SpoofedMethod` allows; and the field
  is read from the body alone - never from the query string, where a
  redirect, a referrer or a log would carry it around. The
  `X-HTTP-Method-Override` header does the same for a client behind a
  proxy that refuses the verb outright, under the same allowlist and
  the same POST-only rule; `MethodOverrideConfig.DisableHeader`
  removes that surface for operators who would rather it did not
  exist, and `FieldName`/`HeaderName` rename either input.
- **`KernelConfig.PreRouting`**: Fiber handlers that run before the
  router matches, which is the only point at which a request's verb
  or path can still be changed. A `MiddlewareFunc` runs inside the
  handler the router already chose, by which time a POST that meant
  DELETE has matched the wrong route or been answered 405, and there
  is nothing left to correct. They are deliberately typed as
  `fiber.Handler` rather than `MiddlewareFunc` so they cannot be
  tidied into the ordinary stack, where they would silently stop
  working. Because they run first - before the session, too -
  everything downstream sees the verb that will actually be
  dispatched: the CSRF check keys off the method, and the logger
  records it.
- **`view.SpoofedMethod(declared)`** normalises a verb declared by a
  form and reports whether a form may legitimately declare it, so the
  side writing `_method` and the side honouring it cannot disagree: a
  renderer emitting a verb the server will not act on produces a
  button that answers 405, and a server acting on a verb no form may
  write is a forging surface. The allowlist is PUT, PATCH and DELETE.
  GET is deliberately absent, and `method_field` now asks the same
  function.
- **`schema.Grammar.CompileComments(bp)`**: a column's `Comment(...)`
  was recorded on the definition and never reached the database.
  MySQL now writes an inline `COMMENT`; PostgreSQL, which has no
  inline form, emits `COMMENT ON COLUMN` - run by `Builder.Create`
  after the `CREATE TABLE` and by `CompileAlter` after an `ADD
  COLUMN`; SQLite has no column comments and ignores them. **A
  `Grammar` implemented outside the framework has to add the
  method.**

Four packages had their public surface untested and now do not:
`container` (67.1%) and `log` (60.0%), both now at 100%; the `http`
package's own `TestRequest`/`TestResponse` toolkit together with most
of `request.go` and the file, stream, redirect and cookie helpers in
`response.go`, 67.3% to 90.5%; and `database/schema`, where only the
SQLite grammar had ever been exercised - golden-SQL tests now cover
every `Compile*` method of all three grammars, the blueprint column
helpers, the builder's failure paths and the dumper, 49.6% to 97.1%.
Nearly everything under **Fixed** is something they turned up. The
example application gains the stylesheet, templates and `/assets`
route it was missing, and its edit, delete and revoke controls are
plain HTML forms carrying `method_field`, wired through
`routes.PreRouting()`.

### Fixed - round 9

- **A component was wrapped in the site's layout.** Components were
  rendered through `RenderString`, which applies the configured
  default layout, so every tag, badge and alert arrived carrying a
  second copy of the page's chrome. A component is a fragment of the
  page that calls it and is now rendered with no layout at all.
- **A connection that broke before it sent a request was reported as
  a failed request.** Fiber funnels the fasthttp server's
  connection-level failures - a read timeout on a socket that never
  spoke, a peer that vanishes mid-header - into the application's
  error handler with an entirely empty context, whose `Path()` and
  `Method()` answer with fasthttp's stand-ins. A browser abandoning a
  speculative preconnect therefore logged an application error
  against a `GET /` nobody ever made, continuously on a public site.
  The kernel now recognises them - fasthttp's `ConnRequestNum` is
  still zero and no headers were parsed - logs them at debug with
  only the peer and the cause, and answers with 408 or the
  `fiber.Error` code instead of running the application's error
  handler.
- **`Request.IPs()` believed `X-Forwarded-For` from anyone**, while
  `IP()` honoured `KernelConfig.TrustedProxies` - so a handler that
  rate-limited or allowlisted on `IPs()[0]` was reading an address
  the client chose. It now returns the connecting address unless the
  request arrived through a declared trusted proxy, so `IPs()[0]` and
  `IP()` always agree. It checks Fiber's `EnableTrustedProxyCheck`
  first, because `IsProxyTrusted()` answers true when the check is
  off.
- **`Request.Has` could not tell "sent empty" from "absent"**: it was
  `Input(key) != ""`, so a field the user cleared reported missing -
  which for a PATCH is the difference between leaving a column alone
  and blanking it. It is now presence-based across route parameters,
  query string, form body, multipart values and files, and a JSON
  object body. **A caller that meant "has a value" wants `Filled`**,
  which still treats whitespace as empty.
- **A middleware calling `ctx.Next()` skipped the rest of the
  stack.** The router never populated `ctx.next`, so the call fell
  through to Fiber's own chain instead of the framework's, dropping
  every remaining `MiddlewareFunc` and the route handler with no
  error - and `ctx.Next()` and `next()` are indistinguishable at a
  glance. `executeMiddleware` publishes the continuation on the
  context now, and clears it before the handler so a handler calling
  `ctx.Next()` cannot re-enter itself.
- **`Response.RedirectRoute` ignored named routes** and redirected to
  `/<name>`, producing a 404 the caller could not tell from a real
  one; it was documented as deprecated for exactly that reason. The
  router that dispatched the request is now recorded as a Fiber
  local, so the name resolves against the same table
  `ctx.RedirectToRoute` reads, params are substituted, and an unknown
  name is an error rather than a redirect. `Context.router()` gained
  the same fallback, so a fallback handler - which matched no route -
  can resolve names too. The deprecation is lifted;
  `ctx.RedirectToRoute` is still preferable where a `Context` is at
  hand, because it returns a redirector that can flash input and
  errors.
- **`NewCookie` returned a type `Response.Cookie` would not accept.**
  The builder handed back `*http.Cookie` and the setter took
  `*contracts.Cookie` - two identical structs in two packages, with
  no conversion, so a cookie built by the framework had to be copied
  field by field by the caller. `http.Cookie` is now an alias for
  `contracts.Cookie` and the builder methods (`WithPath`,
  `WithDomain`, `WithMaxAge`, `WithSecure`, `WithHTTPOnly`,
  `WithSameSite`) live there, so both spellings are one type.
- **`TestRequest.WithBasicAuth` sent the credentials unencoded**, so
  every test of a Basic-auth endpoint exercised a header no client
  sends. It base64-encodes them now, as RFC 7617 requires.
- **`Container.Shutdown` and `ShutdownWithContext` returned an error
  on success.** They handed back samber/do's `*ShutdownReport`
  verbatim, and that is non-nil even when every hook succeeded, so
  `if err := c.Shutdown(); err != nil` fired on every clean shutdown.
  They return nil on success now, and the report - which describes
  the failing services - only when something failed. **An application
  working around this by discarding the error can stop.**
- **`Container.Has` disagreed with `Make`.** It consulted a parallel
  bindings map that the generic `Provide*`/`Override*` helpers never
  wrote and `Shutdown` never cleared, so a service registered
  generically reported absent and a torn-down one reported present.
  It asks the injector directly now and the map is gone; the
  container's mutex is kept only to serialise the check-then-register
  sequence in `Bind`, `Singleton` and `Instance`, which `do` panics
  on if two goroutines race it.
- **`Logger.Fatal` did not exit and `Logger.Panic` did not panic.**
  Both went through zerolog's `WithLevel`, which writes the record
  and does nothing else, so a fatal condition logged and the program
  carried on. `Fatal` now writes and then exits with status 1
  (through an unexported seam tests can stub), `Panic` writes and
  then panics with the message, and `LogManager` delegates to its
  default channel so the exit or panic happens once. As with
  zerolog's own, both act even when the configured level filters the
  record out. **Code that called `Fatal` expecting to continue will
  now terminate.**
- **`LogManager.Stack` wrote to the first channel only** - a stack of
  `daily` and `stderr` quietly dropped one of them. It fans out to
  every named channel now: `WithField`/`WithFields`/`WithContext`/
  `WithError` derive each member, `Level` reports the most verbose
  member (a record is emitted if any channel accepts it), `SetLevel`
  sets them all, and `Fatal`/`Panic` write everywhere before exiting
  or panicking exactly once. Unknown names fall back to the default
  channel, matching `Channel`; names that collapse onto one channel
  are not duplicated, and a stack of one returns that channel itself.
- **MySQL `MODIFY COLUMN` asserted a `NOT NULL` nobody asked for.**
  MySQL replaces the whole column definition, so a migration that
  only widened a type was silently rewriting the column as `NOT
  NULL` - and failing against the NULLs already stored. Nullability
  is now emitted on the modify path only when the caller set it
  (`Nullable()` records `NullableExplicitlySet`), mirroring what the
  Postgres grammar already did; `CREATE TABLE` and `ADD COLUMN` still
  default to `NOT NULL`, where there is nothing prior to preserve.
- **Two columns flagged `Primary()` produced SQL no driver
  accepts**: an inline `PRIMARY KEY` on each column *and* the
  table-level `PRIMARY KEY (a, b)` clause. All three grammars now
  suppress the inline form when more than one column is flagged, and
  declare the key once as a table constraint.
- **Postgres `CompileTableExists` matched any schema in the
  database**, so `HasTable("users")` reported true for an
  `archive.users` the connection cannot reach. It is scoped to
  `current_schema()` now, matching the MySQL grammar's
  `table_schema = DATABASE()`.
- **`DropIndex` is idempotent on MariaDB now**, as it already was on
  SQLite and PostgreSQL. `DROP INDEX IF EXISTS` is MariaDB-only
  syntax - MySQL's grammar has never had it, through 8.x and 9.x - so
  emitting it for both would have made every `DropIndex` migration a
  syntax error on MySQL. `MySQLGrammar` gains a `MariaDB` flag, set
  by `NewGrammar("mariadb")` (which no longer returns the same
  grammar as `NewGrammar("mysql")`), and only that dialect gets `IF
  EXISTS`. Dropping an index that is already gone still fails on
  MySQL; a migration that must tolerate it has to consult
  `information_schema.STATISTICS` itself.
- **The Postgres test container was intermittently unreachable from
  the host.** `testutil.SetupPostgresContainer` published on
  `127.0.0.1:0`, and docker allocates those ports sequentially from
  32768 - inside the kernel's ephemeral range. On engines whose
  forwarder binds in another network namespace (Docker Desktop on
  WSL2 and macOS) that bind fails silently when a local socket
  already holds the port as its source port, which a full `go test
  ./...` opening hundreds of connections makes happen now and then:
  the container is healthy, `docker port` reports the mapping, and
  every host connection is refused for the container's whole
  lifetime. The old readiness probe could not notice, because it ran
  `psql` inside the container, on a path the tests never take. Setup
  now picks the host port itself - at random below the ephemeral
  range and verified free, so the collision cannot happen by
  construction - waits for readiness from the host with a real
  `SELECT 1` through the published port, which also covers the
  image's temporary unix-socket-only server and its "starting up"
  window, and treats "refused from the host while postgres answers
  inside the container" as a dead forward, replacing the container on
  a fresh port up to three times with a message naming the symptom.
  The probe pulls in `lib/pq`, a database driver; the package still
  drives docker through its CLI and carries no container-runtime
  dependency.

### Security - round 8: an adversarial pass over the framework

Most of what was probed held: operators are allowlisted, identifiers are
quoted, `Back` refuses to leave the host, tokens are hashed and compared
in constant time, templates escape by default, CORS panics on the
wildcard-plus-credentials combination, and the dev panel refuses to
mount in production. Six things did not.

- **`Select` emitted client SQL.** A column containing parentheses was
  passed through as an expression, so a query built from a client-chosen
  field list could smuggle in a subquery. `Select`/`AddSelect` now quote
  every column as the identifier it is; **`SelectRaw` is the explicit
  door for an expression**, and the aggregates use it. A caller passing
  `COUNT(*)` to `Select` must move it to `SelectRaw`.
- **A component slot rendered a plain string as raw HTML**, which is
  stored XSS behind an invisible opt-in: a slot is usually filled from a
  handler, and a handler's data is a request's data. A string is now
  escaped; markup says so by arriving as `template.HTML`, which is what
  `raw` produces. A template passing literal markup to a slot needs
  `(raw "...")`.
- **`ctx.Bind` filled a model's primary key and timestamps from the
  request** - enough to write over another row. Those columns are
  cleared after binding, through the new `database.ServerOwned`.
- **The scaffolded login was unthrottled.** `make:auth` now rate-limits
  the endpoints that check a credential, keyed by address as well as IP
  so one attacker cannot lock every account out and one office NAT is
  not one bucket. `Controller.Limiter` takes the shared cache store.
- **There was no safe way to honour a "next" URL**, so applications
  write `RedirectTo(ctx.Query("next"))` and ship an open redirect.
  **`ctx.Intended(fallback)`** is Laravel's answer: the auth middleware
  records where a guest was headed, and Intended honours it only when it
  stays on this host.
- **`APP_DEBUG` could not be turned on.** The flag was read from the
  environment before configuration existed, so `debug: true` in
  `config/app.yaml` did nothing and the debug error page was
  unreachable. Configuration now wins where it says something, with the
  environment variable as the fallback and off as the default.

The session provider warns when a production application hands out a
cookie that is not Secure. The example gains the security headers it was
not sending, scopes CORS to the JSON API rather than the session-backed
HTML site, and defaults both `session.secure` and `app.debug` to the
safe value so a deployment that forgets to say is not the one that
leaks.

Parameter binding - the SQL feature that actually stops injection - was
already used for every value the query layer sends, and is now pinned by
tests: seven injection payloads round-trip as data through every value
clause, an INSERT and an UPDATE; the MySQL DSN is asserted not to carry
`interpolateParams` (which replaces server-side binding with client-side
escaping) or `multiStatements` (which lets one call run several). The
tests also record what binding does *not* buy: `modernc.org/sqlite`
executes a trailing statement even when the call has bindings, so a
mistake in the SQL runs rather than misreads - which is the reason
identifiers are quoted instead of trusted.

Forty security tests cover all of it, and the classes that already held:
IDOR across every write route, mass assignment through both the form and
the JSON API, session fixation on login and logout, cookie flags,
account enumeration, token forgery, traversal, and what an error page
and a 403 are allowed to say.

### Added - round 7: an example application, and what it exposed

The framework had grown a lot of Laravel-shaped surface with no
application exercising it end to end. `example/` is now a small blog -
authentication, policies, form requests, morph relations, a queued job,
a token API, a console command and scheduled tasks - with fifty-seven
feature tests driving it through its real routes, middleware and database.
Building it found seventeen defects. Everything below is one of them.

- **View layouts**: `view.Manager.SetLayout` (and `view.layout` in
  configuration) wraps every rendered page in a layout, which receives
  the page as `{{.content}}`. `ctx.ViewIn(layout, name, data)` picks a
  different one, and an empty layout opts out - a fragment has no
  business carrying the site's chrome. Composition was `{{template}}`
  includes before this, which cannot wrap a page in anything.
- **The kernel installs the session middleware** from the registered
  session manager. Every application had to remember
  `kernel.UseFiber(manager.Middleware())` itself, which is how a login
  flow ends up working under test and failing in the browser.
  `KernelConfig.DisableSession` turns it off for an application that
  places the middleware itself.
- **`auth.ResolveUser(guard)`**: the user a public page still needs to
  know about - to greet a reader, show an edit link, or let a policy see
  a draft its author is entitled to - without requiring one. Guarding a
  route is still `auth.Middleware`'s job.
- **`auth.CanBy[T](gate, ability, param, column)`**: the `can` middleware
  for a route addressed by a slug, uuid or email rather than by its
  primary key.
- **`ctx.CreatedResource(data)`**: a 201 with the same `data` envelope
  `ctx.Resource` uses, so a client reads `data.*` whether it just wrote
  the record or fetched it.
- **`database.TableNameOf(value)`**: the table a value's model maps to,
  where `TableNameFor[T]` needs a type - which is what a polymorphic
  column has when all it holds is an interface.
- **`Manager.SetMailer`** on the notification manager, and a fallback to
  the application's default mailer when it was built without one. A
  manager built at boot held the mailer that existed then, so swapping in
  an array mailer for a test never reached the mail channel.
- **`console.Option.TakesValue`**: an option that takes a value but has
  no sensible default. Without it `--since 2020-01-01` parsed the date as
  a positional argument, because an empty default meant "boolean flag".
- **`middleware.CSRFConfig.Except`**: paths exempt from verification, for
  an endpoint authenticated by bearer token rather than cookie - without
  a cookie there is no cross-site request to forge. An exempt path still
  gets a token issued, so a form rendered by one can post to a guarded
  path.
- **Every `make:*` Go stub is compiled against the framework in a test.**
  Only `make:auth` was, which is how a policy stub teaching a fragile
  comparison and a resource stub whose own doc example did not match its
  signature both survived.
- **`Session.HasOld(key)`**, answering by key rather than by comparing a
  value against a sentinel.
- **`mail.SendDefault(mailable)`**: sends through the application's
  mailer, resolved when the message is sent rather than when the handler
  was wired - the same reason the notification manager needed
  `SetMailer`.
- **`devtools.RegisterRoutes(router, recorder, path)`**: mounts the panel
  on a router, which is where applications register routes. It refuses in
  production for the same reason `Register` does.

### Fixed - round 7

- **A validation rule was applied to an attribute that was not
  submitted.** `ValidateMap` failed every rule on a key absent from the
  data, so `unique=posts.slug` reported "has already been taken" for a
  field nobody filled in. Rules about a value are now skipped for an
  absent attribute, as they are in Laravel; rules about presence still
  apply.
- **Form-request `Rules()` ran against the raw input**, so a value
  `PrepareForValidation` derived - a slug from a title - was never
  checked. They now run against the prepared request, with input the
  struct does not bind still visible to them.
- **Configured paths were resolved against the working directory**
  rather than the application root, so `resources/views` only worked when
  the binary ran from that directory. Views, translations, session files
  and the log file now all resolve against the base path; an absolute
  path is left alone.
- **`TestRequest.WithForm` concatenated fields instead of encoding
  them**, truncating any value containing a space, an ampersand or a plus
  sign - which is most form values worth testing.
- **A token's `tokenable_type` held a Go type string**, package path and
  all, so moving the model to another package would orphan every token
  ever issued. It now holds the model's table name, like every other
  polymorphic column in the framework.
- **`Attach`/`Detach`/`Sync` refused a `morphToMany` relation**, so a
  polymorphic pivot could be read but never written.
- **`OldInput.Has` compared against a sentinel string**, so a flashed
  value equal to that sentinel reported absent. It asks the session by
  key now.
- **The `make:policy` stub compared an `int64` id with the `any` an
  identifier is.** That compiles, and is false forever when the two hold
  different numeric types - a policy that denies everything with no
  error to find. The stub asserts the identifier instead, and says why.
- **The `make:resource` stub's doc example did not match its own
  signature**, so the first thing a developer copied out of it failed.
- **The scaffolded password reset did not reset the password.** The
  generated controller left the two things the flow exists for - mailing
  the link and storing the new password - as `TODO` comments, so a
  reset reported success and changed nothing. `Controller.SendLink` and
  `Controller.UpdatePassword` are now hooks the application fills in,
  like `Create` for registration, and `UpdatePassword` runs inside
  `Consume` so a token is spent only when the password really changed.

### Added - round 6: console, authorization, and the surrounding tooling

- **Console command base**: `console.Command` declares arguments and
  options; the handler talks to the user through a context carrying
  output helpers (`Line`/`Info`/`Warn`/`Error`/`Table`/`WithProgressBar`),
  prompts (`Ask`/`Secret`/`Confirm`/`Choice`), and `Call` for invoking
  another command. Output goes through the command's streams, so commands
  are testable; colour is suppressed off-terminal and under `NO_COLOR`;
  prompts honour `--no-interaction`, so a command in cron never blocks on
  input that will not arrive; `Secret` disables terminal echo.
- **New commands**: `migrate:refresh`, `db:wipe` (refuses production
  without `--force`), `db:show`, `db:table`, `cache:clear`,
  `cache:forget`, `storage:link`, `config:show` (credentials masked
  unless `--show-secrets`), `schedule:test`, `event:list`.
- **Fourteen `make:` generators** - mail, notification, factory,
  resource, rule, observer, cast, scope, channel, exception, enum, test,
  view, component - plus `make:auth`, which scaffolds the login,
  registration and password-reset flows. Every generated Go stub is
  compiled against the framework in a test, not just parsed.
- **Policies**: `auth.RegisterPolicy[Post](gate, &PostPolicy{})` binds a
  policy struct to a model type; the gate answers by model, kebab-casing
  method names so `ViewAny` answers `"view-any"`. Registration rejects a
  bool-returning method with the wrong arguments, since that typo would
  otherwise deny silently forever.
- **Request authorization**: `ctx.Can`/`Cannot`/`Authorize` and
  `auth.GateMiddleware`, plus the `auth.Can[T]`/`auth.CanAny[T]` route
  middleware. With no gate bound the request fails closed. Views receive
  the gate as `.gate`.
- **Personal access tokens**: a Sanctum-shaped table, repository and
  guard. Only the SHA-256 of the secret is stored, compared in constant
  time; abilities, expiry, `RevokeAll` and `PruneExpired` included, with
  `auth.RequireAbility` for guarding a route.
- **Scheduler**: more frequencies, `Timezone`/`In`, `When`/`Skip`/
  `Between`/`UnlessBetween`/`Environments`, `Exec` for shell commands
  (with output capture), `Job` for queue dispatch, before/after/success/
  failure hooks, and `OnOneServer` backed by a shared cache lock.
- **Mailables**: `mail.Mailable` (Envelope/Content/Attachments) with
  `mail.Send`, `mail.SendWith`, and `mail.To(...).Send(mailable)`.
- **Notification channels**: broadcast and webhook (a Slack or Teams
  incoming webhook is a URL to POST to), `Manager.Extend` for channels of
  your own, and `notifications.NewFake` with assertions.
- **Model layer**: `morphTo` with a morph registry, `ToMap`/`ToMapSlice`
  honouring Hidden/Visible/Appends, `Fresh`/`Refresh`/`Replicate`/`Is`,
  and factory `State`/`Sequence`.
- **Testing**: `TestCase.ActingAs`/`ActingAsGuest`, a cookie jar so a
  session survives a redirect, `AssertJsonMissing`/`AssertHeaderMissing`/
  `AssertCookie`/`AssertLocationContains`, and `testutil/dbtest` database
  assertions.
- **Support**: a fluent `Str.Of` chain and two dozen string helpers,
  slice/map helpers (MapSlice, Filter, Reduce, Unique, Chunk, GroupBy,
  KeyBy, Only, Except, Partition, ...), `Num` formatting, and
  `support.Pipe`.
- **Dev panel**: `devtools` records requests and queries in a ring buffer
  and serves them at `/_genesys`. It refuses to mount in production, does
  not record itself, and withholds query bindings unless asked.

- **Queue operations**: `queue:monitor` reports queue sizes and flags a
  backlog above `--max`; `queue:restart` leaves a signal that workers
  watching for it honour between jobs, so a deploy replaces workers
  without killing a job mid-flight.

### Changed - round 6

- **`Queue.Size` returns `(int64, error)`** on every driver. The memory
  and redis drivers returned a bare `int`, swallowing errors - a monitor
  reading an unreachable queue as empty is worse than one that says it
  cannot tell - and the inconsistency made a common `SizeProvider`
  interface impossible.

### Fixed - round 6

- **`Response.RedirectRoute`** cannot resolve route names (it holds no
  router) and is documented as deprecated in favour of
  `ctx.RedirectToRoute`.
- **`make:policy`** generated `gate.Define` calls rather than a policy,
  and did not suffix the type name.

### Added - round 5: the web request lifecycle

- **Request ergonomics**: `ctx.User()`/`SetUser()`/`HasUser()` with the
  typed `http.UserAs[T]` and `auth.UserFrom(ctx)`; `ctx.Session()`,
  `ctx.Old()`, `ctx.Errors()`; and `ctx.Route()`/`RouteName()`/`RouteIs()`
  with `users.*` wildcards. `auth.Middleware` resolves the user once per
  request instead of every handler re-resolving it.
- **Fluent redirects**: `ctx.Back()`/`RedirectTo()`/`RedirectToRoute()`
  return a builder with `WithErrors()`, `WithInput()`, `With()`, and
  `Status()`. `WithErrors` accepts `map[string][]string`, an
  `*errors.ValidationError`, a `*support.MessageBag`, or a plain error;
  `WithInput()` never flashes password fields.
- **Validation failures branch on the client**: API clients keep the 422
  envelope, browsers are redirected back to the form with the messages and
  their old input flashed. Without a session the 422 shape is kept rather
  than a redirect that loses the errors.
- **Shared view data**: `ctx.View` layers `errors`, `old`, `session`,
  `user`, and `csrf_token` under the handler's own data.
- **Form request lifecycle**: optional `PrepareForValidation`,
  `Authorize`, `Rules`, `Messages`, `Attributes`, and `AfterValidation`.
  Authorization runs before validation; per-request messages go through
  `Validator.WithOverrides` rather than mutating the shared validator.
- **Database and conditional rules**: `unique=users.email` (with Laravel's
  ignore argument, `unique=users.email.42[.column]`), `exists=users.email`,
  `confirmed`, `prohibited`, and Laravel-shaped messages for
  `required_if`/`unless`/`with`/`without`. Both database rules fail closed
  when no connection is available, and only accept plain identifiers.
- **View helpers and composers**: `route`, `url`, `asset`, `config`,
  `trans`, `csrf_field`, `method_field`, plus
  `Manager.Composer("partials.*", fn)`. Helpers resolve their dependency
  at render time, so provider order does not matter, and degrade to empty
  rather than failing to parse when unwired.
- **`support.MessageBag`**: `Has`/`First`/`Get`/`All`/`Any`/`Keys`, the
  bag flashed on validation failure and shared with views.

### Fixed - round 5

- **Route middleware chained after registration never ran**:
  `GET(path, h).Middleware(auth.Middleware(guard))` captured the middleware
  slice by value at registration, so appending to it silently left the
  route unprotected. Route middleware is now read at request time.
- **Sessions were discarded when a handler returned an error**: the
  middleware returned early without saving, so anything written while
  handling a failing request was lost.
- **`Request.All()`/`Input()` ignored JSON bodies**: for a JSON API
  request - where the body is all the input there is - they reported no
  input at all.
- **`Response.RedirectRoute` cannot resolve route names** (it holds no
  router) and is documented as deprecated in favour of
  `ctx.RedirectToRoute`.

### Added - round 4: closing the core parity gaps

- **Polymorphic relations**: `morphOne`/`morphMany`/`morphToMany` via
  `rel:"morphMany,as:commentable"`; the morph type column stores the
  parent's table name. Eager loading, `Has`/`WhereHas`, and `WithCount`
  all honour the morph type.
- **Through relations**: `hasManyThrough`/`hasOneThrough` via
  `rel:"hasManyThrough,through:users"`, with batched two-hop eager
  loading and joined existence queries.
- **Relation counts**: `Query[T]().WithCount("Posts")` fills a
  `PostsCount int64 \`db:"-"\`` field with one grouped query per
  relation, across every relation kind.
- **Attribute casting**: `db:"settings,json"` marshals any field to a
  JSON column and back; `db:"ssn,encrypted"` (string fields) encrypts
  at rest with the application key - the struct always holds plaintext,
  and dirty tracking stays exact. Wired automatically by the
  EncryptionServiceProvider.
- **Write helpers**: atomic `Increment`/`Decrement` on model queries,
  bulk `Upsert` (ON CONFLICT / ON DUPLICATE KEY, with timestamp
  stamping) on the builder and `database.Upsert[T]`, and
  `database.Touch` to bump `updated_at`.
- **Query builder**: `LockForUpdate`/`SharedLock` (per driver),
  `Union`/`UnionAll` with cross-driver placeholder renumbering and
  ORDER BY applying to the combined result, `WhereJSON("meta",
  "specs.weight", ">", 10)` JSON-path constraints, and `CrossJoin`.
- **Read/write splitting**: `read_hosts` on a connection routes read
  queries round-robin over replica pools while writes and transactions
  stay on the primary.
- **Job timeouts**: `worker.Timeout` / a job's `Timeout()` bounds each
  attempt; timed-out jobs fail into the normal retry path, and
  `ContextJob` handlers receive the deadline through their context.
  `queue:prune-failed --hours` deletes old failed jobs on every driver.
- **Queued event listeners**: `events.ListenQueued` serializes events
  onto the queue for workers to replay; `Dispatcher.Subscribe` registers
  event subscribers.
- **Cache tags**: `cache.Tags(store, "users").Put/Get/Remember/Flush`
  with version-keyed invalidation that works across processes on shared
  stores.
- **Presence channels + multi-node broadcasting**: `presence-` channels
  track member info (`genesys:here`/`joining`/`leaving`), and
  `hub.ConnectRedis` joins hubs to a Redis pub/sub backplane so
  broadcasts reach every node.
- **Encrypted cookies**: `middleware.EncryptCookies(encrypter,
  except...)` - browsers hold ciphertext, handlers read plaintext,
  forged cookies are dropped.
- **HTTP client fake**: `client.NewFake().Respond(...)` with request
  recording and `AssertSent`/`AssertNothingSent` - Laravel's
  `Http::fake()`.
- **Mail manager**: named mailers with a default, a failover mailer
  chain, and `mail.SendQueued` for worker-delivered messages.
- **Validation wildcards**: `items.*.email` rules on `ValidateMap`,
  reporting failures under their element index.
- **Contextual container bindings**: `c.When("reports").Needs("disk").
  Give(...)` consulted by `MakeFor`.
- **Test scaffolding**: `filesystem.NewFakeDisk()` (Storage::fake with
  assertions) and a `router.Health()` liveness endpoint (Laravel 11's
  `/up`).

### Fixed - maintenance mode wiring

- **Maintenance mode was inert out of the box**: `genesys down` wrote the
  marker file, but neither the example app, the `routes.go` generated by
  `genesys new`, nor the fallback middleware stack in `serve` registered
  `middleware.Maintenance`, so every request still returned 200. All
  three now register it last in the global stack, with the path resolved
  against `app.BasePath()` so it matches where the command writes.

### Fixed - whole-project audit

A framework-wide adversarial review; the notable fixes, by area:

- **Queue durability**: the redis driver now parks popped jobs on a
  reserved set via atomic Lua scripts (Laravel's `retry_after`), so a
  worker crash can no longer lose a job; the database driver reclaims
  reservations older than `RetryAfter`; delayed-job migration is
  atomic; queue keys are namespaced so a queue named "failed" cannot
  collide with the failed list. MySQL `[]byte` columns decode correctly.
- **Batches**: a failing-then-retried job settles its batch exactly
  once, on the terminal attempt - counters no longer exceed the total
  and `Catch` no longer fires early. `WithoutOverlapping` postpones a
  blocked job instead of burning attempts; `ReleaseUniqueLock`
  middleware frees a unique job's slot the moment it completes.
  `RegisterJob`'s explicit names now round-trip through serialization.
- **Schema**: table-level `Unique`/`Primary`/`Index` and column-level
  `.Index()` now actually reach the generated SQL (previously silently
  dropped); a real MySQL grammar (backticks, `AUTO_INCREMENT`,
  `MODIFY COLUMN`) replaces the SQLite fallthrough.
- **ORM/query**: `Has`/`WhereHas` correlate self-referential relations
  through an alias; `Count` is correct over `DISTINCT`/`GROUP BY`;
  `Skip` without `Take` emits valid SQL on every driver; `Chunk` and
  cursor pagination enforce their keyset ordering; an outer field now
  overrides an embedded model's column; the `Where`/`Having` operator
  position is whitelisted (SQL-injection hardening); MySQL updates
  count matched rows (`clientFoundRows`) so no-op updates are not
  mistaken for missing rows; error-state connections surface their
  error from `QueryRow` instead of panicking, and concurrent first
  connections no longer leak a pool.
- **Security**: login timing equalisation burns a hash at the real
  default cost; signed URLs canonicalise with escaping so values
  containing `&`/`=` cannot be re-partitioned into smuggled parameters;
  remember-me tokens are stored SHA-256-hashed; CORS refuses the
  wildcard-plus-credentials combination; maintenance-mode secrets
  compare in constant time and the bypass cookie is Secure/SameSite;
  mail rejects addresses containing CRLF and strips newlines from all
  header values (header-injection hardening).
- **Foundation**: configuration is loaded before provider registration
  (so providers can read config in `Register`, as scaffolded apps do);
  deferred providers no longer boot half-initialised; nested container
  resolution can no longer deadlock against concurrent registration;
  `serve` reuses an already-registered RouteServiceProvider, honours
  `--host`, and gracefully shuts down for 10 seconds (previously 10ns).
- **Services**: loggers apply their level to zerolog (Info-default no
  longer emits debug records) and are race-safe; lang placeholders
  apply longest-first; cache lock release is an atomic compare-and-
  delete on memory/redis stores; the HTTP client strips custom headers
  on cross-host redirects; `Str.Limit` is multibyte-safe;
  `Collection.Skip` tolerates negative counts; generator names are
  stripped of path separators; `genesys new` scaffolds from embedded
  templates; `genesys upgrade` fetches `@latest` instead of pinning to
  the CLI's own version; notifications populate `CreatedAt`/`ReadAt`;
  the broadcast hub closes a dropped client's connection; the scheduler
  no longer skips minutes while a slow task runs.

### Added
- **ORM transactions**: `database.WithinTransaction(fn(tx *TxScope))`
  with an optional trailing scope on every ORM helper (and
  `AttachScoped`/`LoadScoped`-style variants), so creates, updates,
  deletes, soft deletes, and pivot writes are all-or-nothing.
  Previously ORM writes inside a transaction callback silently escaped
  it.
- **FirstOrCreate / UpdateOrCreate** (scope-aware; update keeps the
  found row's id and creation timestamp).
- **MySQL/MariaDB**: DSN building, driver mapping, backtick grammar
  normalization; apps register go-sql-driver/mysql with a blank import.
- **S3 temporary URLs**: `disk.TemporaryURL(ctx, path, ttl)` presigned
  GET links, with manager and storage-facade passthroughs.
- **Named queues**: `PushOn`/`LaterOn` across memory/database/redis
  drivers and priority draining via `worker.Queues` /
  `queue:work --queue=high,default`.
- **Templated mail**: `Message.ViewHTML`/`ViewText` render bodies
  through the view layer, deferring render errors to send time.
- **Queued notifications**: `RegisterQueued[T]` + `SendQueued` resolve
  channel routes at dispatch into a serializable job any worker can
  deliver.
- **Relation existence queries**: `Has`/`WhereHas`/`OrWhereHas`/
  `DoesntHave` with correlated EXISTS (pivot join for belongsToMany),
  dotted nested paths, and related-table constraints; query builder
  `WhereExists`/`WhereNotExists`/`WhereInSub` with cross-driver
  placeholder renumbering.
- **Relationship writes**: `Attach`/`Detach`/`Sync`/`Toggle` pivot
  management, `CreateFor` (hasOne/hasMany create with FK fill), and
  `Associate`/`Dissociate` for belongsTo. Reloading relations after a
  detach now clears stale fields.
- **Cursor pagination** (`CursorPaginate` on builder and ORM) and
  delete-safe keyset `Chunk`/`Each`.
- **Queue**: worker + per-job middleware (`worker.Use`,
  `WithoutOverlapping` over cache locks, `DispatchUnique` dedupe) and a
  database-backed `job_batches` repository making batch progress visible
  across processes (`queue.FindBatch`).
- **Broadcasting** (`broadcast`): WebSocket hub with public and
  authorized private channels, JSON subscribe protocol, slow-consumer
  protection, and a dispatcher bridge (`Broadcastable` events push to
  their channel). Dispatcher gains `ListenAll` wildcard listeners.
- **View components**: `{{component "alert" (dict ...)}}` renders
  templates under components/ with slot content via `{{slot .}}`.
- **Localization**: locale-pinned translator views
  (`translator.In("de")`), `DetectLocale` middleware
  (query/session/Accept-Language), and translated validation messages
  and attribute names via `validator.SetTranslator`.
- **Subdomain routing**: `router.Domain("{account}.example.com", ...)`
  with captured domain parameters and host fall-through.
- **Config validation**: `config.Validate`/`MustValidate` fail fast on
  missing keys at boot.
- **ORM relationships**: `rel` struct tags (hasOne/hasMany/belongsTo/
  belongsToMany) with Laravel-convention keys, batched eager loading via
  `With("Posts", "Posts.Tags")` (one query per relation, nested paths),
  and lazy `Load`/`LoadAll`.
- **Soft deletes**: `database.SoftDeletes` embed; queries hide trashed
  rows by default with `WithTrashed`/`OnlyTrashed`/`Restore`/
  `ForceDelete`; eager loads exclude trashed relations. Local query
  scopes via `Scope(fns...)`.
- **Model lifecycle**: Creating/Created/Updating/Updated/Saving/Saved/
  Deleting/Deleted hooks and `database.Observe` observers; dirty
  tracking (`IsDirty`/`GetDirty`/`GetOriginal`) with partial updates
  that only write changed columns.
- **Redis drivers** for cache (`RedisStore`), sessions (`RedisStorage`),
  and queue (`RedisQueue` with delayed jobs and a failed list), tested
  against miniredis.
- **Cache locks** (`cache.NewLock`, `WithLock`) and a cache-backed named
  `Throttle` middleware with X-RateLimit/Retry-After headers.
- **Testing**: `http.NewTestCase` request/assertion DSL, `queue.NewFake`
  with `AssertPushed[T]`, `dispatcher.Fake()` (Event::fake), and
  ArrayMailer assertion helpers.
- **Notifications** (`notifications`): mail + database channels,
  on-demand routes, unread feeds, `facades/notify`.
- **Auth**: password reset broker (hashed single-use tokens, throttling,
  expiry), signed email verification links, and remember-me persistent
  logins with token cycling on logout.
- **Queue bus**: `queue.Chain` (sequential jobs) and `queue.NewBatch`
  with `Then`/`Catch`/`Finally` callbacks and progress tracking.
- **Maintenance mode**: `genesys down`/`up` + `middleware.Maintenance`
  (503, Retry-After, secret bypass).
- **DB query listener**: `manager.Listen` fires QueryEvents with SQL,
  bindings, duration, and error for every query.
- **Helpers**: `support.Dump`/`Dd`, `support.DataGet` with wildcards,
  and the `support/faker` package for factories and seeders.
- **Query builder** (`query` package): fluent Where/Join/GroupBy/Having/
  OrderBy, aggregates, Pluck/Value/Exists, Insert/Update/Delete/Increment,
  per-driver grammar (postgres `$n`, mysql backticks), `Paginate`/
  `SimplePaginate`, and `db.Table(...)` entry points.
- **ORM** (`database`): embeddable `Model`, generic `All/Find/FirstWhere/
  Create/Save/Update/Delete`, typed `Query[T]()` with pagination, table
  name inference, automatic timestamps, struct scanning with `db` tags.
- **Collections** (`support/collection`): generic fluent collections with
  Map/Filter/Reduce/GroupBy/KeyBy/Pluck/Unique/Sum and more.
- **Cache**: file store, `Has/Add/Pull/Forever/Increment/Decrement`,
  `Remember`/`RememberForever`, config-driven stores, `facades/cache`.
- **Queue**: job serialization registry, memory and database drivers,
  worker with retries/backoff/panic recovery, delayed dispatch, failed-job
  storage, `queue:work`/`queue:failed`/`queue:retry` commands.
- **Sessions**: file and database storage drivers, correct one-request
  flash lifecycle, `FlashInput`/`Old` helpers.
- **Encryption** (`crypt`): AES-256-GCM keyed by `APP_KEY`, plus the
  `key:generate` command and `facades/crypt`.
- **Views** (`view`): html/template manager with dot-notation names,
  layouts/partials, shared data, dev reload, `ctx.View`.
- **Form requests**: `http.ValidateRequest[T]` with Laravel-shaped 422
  responses; `ctx.Resource`/`ctx.Paginated` response envelopes.
- **Authentication** (`auth`): session and token guards, ORM user
  provider, login/logout/attempt with session regeneration, middleware.
- **Authorization**: `auth.Gate` with Define/Allows/Denies/Authorize and
  before-hooks; `make:policy` scaffolding.
- **Scheduler** (`schedule`): cron expressions, fluent frequencies,
  overlap prevention, `schedule:run`/`schedule:work`/`schedule:list`.
- **Mail** (`mail`): MIME message builder, SMTP (TLS/STARTTLS), log and
  array drivers, `facades/mail`.
- **HTTP client** (`client`): fluent outbound requests with retries.
- **Localization** (`lang`): per-locale YAML files, `Trans`/`TransChoice`.
- **Signed URLs** (`urlsign`) and `middleware.ValidateSignature`.
- **Router**: `Fallback`, `Redirect`, middleware groups and aliases,
  `http.BindModel` route-model binding.
- **Events**: typed generic `events.Listen[T]` / `events.Emit`.
- **Error handling**: content negotiation (HTML error pages for browsers,
  JSON for APIs) with a debug page showing stack traces.
- **Schema builder**: fluent foreign keys with table inference.
- **Seeders & factories**: `seed.Runner`, `db:seed`, `database.NewFactory`.
- **Console**: `migrate:fresh`, `migrate:reset`, `route:list`, `about`,
  `db:seed`, `key:generate`, and `make:job/event/listener/seeder/request/
  command/policy` generators.
- **Facades**: cache, queue, event, log, session, config, route, view,
  auth, gate, crypt, mail, lang (alongside db and storage).
- **CI**: GitHub Actions workflow running vet and the race-enabled test
  suite.

### Hardening
- **Real-PostgreSQL integration tests**: the ORM end-to-end suite
  (CRUD/RETURNING ids, dirty tracking, nested eager loading, WhereHas
  through pivots, soft deletes, cursor pagination, chunking) and the
  connection-manager tests now run against PostgreSQL 16 - via
  `GENESYS_TEST_PG_*` env (a CI services container) or docker on
  demand, skipping when neither is available.
- **Benchmarks** for the hot paths (query compilation, row scanning,
  eager loading, create, dirty checks, WhereHas), smoke-run in CI so
  they cannot rot.
- **Example-app smoke test**: boots the full example application
  (providers, config, routes) and exercises live endpoints, catching
  wiring regressions unit tests miss.
- **CI**: gofmt check, PostgreSQL services container for the
  integration tests, benchmark smoke step, and a govulncheck job.

### Changed
- `sqlc:generate` now shells out to the `sqlc` binary on PATH instead of
  embedding the sqlc library, and passes flags through verbatim. Install
  it with `go install github.com/sqlc-dev/sqlc/cmd/sqlc@latest`. The
  postgres test helper (`testutil.SetupPostgresContainer`) drives the
  docker CLI directly instead of testcontainers-go. Together this
  removes the embedded SQL parser, docker/containerd, grpc, wazero,
  opentelemetry, and testcontainers dependency trees (~60 modules),
  clearing the bulk of the dependency-audit findings.

### Fixed
- Documentation and example configs used `${VAR:default}` for env
  interpolation; the supported syntax is `${VAR:-default}`.
- Session flash data previously persisted forever; it now expires after
  one request as intended.
- `make:model` referenced a template that did not exist.
- `Router.Routes()` now includes routes registered in nested groups.
- Docker-dependent integration tests skip gracefully when no daemon is
  available instead of panicking the whole package.

## [1.1.0] and earlier

See git history.
