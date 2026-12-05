# Console

## Built-in commands

| Command | Purpose |
|---|---|
| `serve [--port --host]` | Start the HTTP server, on `$PORT` (the scaffolded `.env` sets it), else 3000; `--port` overrides both |
| `migrate` | Run pending migrations (`--dump-schema` on by default) |
| `migrate:rollback` | Rollback the last batch |
| `migrate:reset` | Rollback everything |
| `migrate:fresh` | Reset then re-run all migrations |
| `migrate:status` | Show migration state |
| `db:seed [--seeder name]` | Run seeders |
| `queue:work [--queue --tries --sleep --once --stop-when-empty]` | Process jobs |
| `queue:failed` / `queue:retry <id\|all>` | Manage failed jobs |
| `schedule:run` / `schedule:work` / `schedule:list` | Task scheduling |
| `key:generate [--show]` | Generate `APP_KEY` |
| `route:list` | Print all routes |
| `about` | Application/environment summary |
| `db:schema:dump` | Dump the schema to SQL |
| `sqlc:generate` | Run sqlc codegen (requires the `sqlc` binary on PATH) |
| `migrate:refresh [--seed]` | Roll back through each Down, then migrate again |
| `db:wipe [--force]` | Drop every table (refuses production without `--force`) |
| `db:show` / `db:table <table>` | Connection summary, tables and columns |
| `cache:clear [--store]` / `cache:forget <key>` | Flush or drop cache entries |
| `config:show <key> [--show-secrets]` | Print a config section (credentials masked) |
| `storage:link [--force]` | Link `public/storage` to `storage/app/public` |
| `schedule:test <task>` | Run one scheduled task immediately |
| `event:list` | Show registered event listeners |
| `queue:monitor <queues> [--max]` | Report queue sizes and backlogs |
| `queue:restart` | Ask workers to restart after their current job |
| `down` / `up` | Maintenance mode |

Laravel's `config:cache`, `route:cache`, `view:cache` and `optimize` have
no analogue here and are deliberately absent rather than faked: configuration
is parsed once at boot, and routes and views are Go code compiled into the
binary.

## Generators

```
make:controller [-r|--api] [--model]   make:model [-m -f -s -p -c -r -a]
make:migration [--create|--table]      make:middleware   make:provider
make:job          make:event           make:listener [-e]
make:seeder       make:request         make:command [--command]
make:policy [--model]                  make:factory [--model]
make:resource [--model]                make:mail         make:notification
make:rule         make:observer        make:cast         make:scope
make:channel      make:exception       make:enum [--values]
make:test         make:view            make:component    make:auth
```

Run them with the `genesys` binary from anywhere inside the project:

```bash
genesys make:model Post -m
genesys make:migration add_slug_to_posts_table
```

`genesys` writes into the project around the working directory without
compiling it, so a generator still works while the application does not
build - which is exactly when a migration or a model is half written.
The same commands are on the application's own CLI (`go run .
make:model Post`), which has to compile the application first.

Generated files land in the conventional directories (`app/jobs`,
`app/events`, `database/seeders`, ...), never over an existing file.
`make:view` and `make:component` take dot-notation names
(`users.index`); every other generator takes a type name, used as given:
`make:job SendInvoice` writes `SendInvoice`, `make:notification
InvoicePaid` writes `InvoicePaid`. Generated Go is gofmt-formatted and
compiles as written.

**Migrations.** The table is read from the name, the way Laravel reads
it: `create_users_table` creates `users`; `add_role_to_users_table`
(also `_from_` and `_in_`) changes it with `builder.Table`. `--create`
and `--table` name the table outright. A migration is added to
`WithMigrations` in `bootstrap/app.go`, and its timestamp is always
later than the newest one there, so migrations made in the same second
still run in the order they were made.

**Models and what acts on them.** `make:model Post` writes the model and
regenerates the table descriptors. `-m` adds a create-table migration,
`-f` a factory, `-s` a seeder, `-p` a policy and `-c` a controller (`-r`
a resource controller, `--api` a JSON one); `-a` writes all of them.
`make:policy`, `make:factory` and `make:resource` act on a model in
`app/models`: `--model`, or their own name without the suffix
(`ProjectPolicy` is for `models.Project`). The generated code uses the
real type, so any number of them share a package. A policy without a
model holds only the abilities that take no instance (`ViewAny`,
`Create`); a factory or resource without one is refused, naming the
`make:model` that would make it.

**Controllers.** `make:controller Post` is an empty controller.
`make:controller PostController -r` serves a model's HTML pages: it loads
the model with `http.BindModel` from a `{post}` route parameter,
validates its own `StorePostRequest`/`UpdatePostRequest` form
requests with `http.ValidateRequest`, renders `posts.*` views, and says
in its comment how to register it -
`r.ResourceParam("posts", "post", &controllers.PostController{})`, every
route under its name with the `{post}` it binds. `--api` is the JSON
variant, without the two form pages, registered with `APIResourceParam`.

**Requests.** `make:request` writes a form request with typed rules,
`validation.Field(&r.Name, rule.Required(), rule.Max(255))`.

**Enums.** `make:enum TaskStatus --values=todo,in_progress,done` writes a
string type with a constant per value, `TaskStatusValues()` and
`IsValid()`. A string enum is stored in a string column as its value - a
model field can be ``Status enums.TaskStatus `db:"status"` `` - and a form
request accepts only its values with
`rule.In(enums.TaskStatusValues()...)`.

**Events.** `make:event` writes a plain struct: an event's name is its
type's, so it needs no `Name` method (add one only to pin a name).
`make:listener SendReceipt --event OrderShipped` types the listener on
`*events.OrderShipped` from `app/events`, ready for `events.Listen` in
`WithEvents`. Without `--event` the listener takes any `events.Event`,
for registering by name with `dispatcher.Listen`.

**Registration.** Each stub says where it is registered: jobs in
`WithJobs`, seeders in `WithSeeders`, commands in `WithCommands`.
`make:command MonitorsAdd` writes a `cli.Command` named `monitors:add`
(the first word is the namespace); `make:command reports:send` or
`--command` names it outright.

**Tests.** `make:test Posts` writes `tests/posts_test.go`, booting the
application with `apptest.Boot(t, bootstrap.App)` and requesting `/`
through `app.HTTP()`. A `Test` suffix is dropped: `make:test PostsTest`
is the same test.

### Authentication scaffolding

`make:auth` writes the login, registration, logout, "remember me" and
password-reset flows - controller, form requests, routes and views - as
ordinary application code:

```
app/http/auth/controller.go
app/http/auth/requests.go
app/http/auth/routes.go
app/http/auth/wiring.go
resources/views/auth/{login,register,forgot_password,reset_password}.html
```

along with whatever of these the application does not have yet: the
`User` model, the `users` migration (with its `remember_token` column),
the `password_reset_tokens` migration, a layout
(`resources/views/layouts/app.html`) and `config/view.yaml`. It then
wires everything in - `WithAuth(auth.NewORMUserProvider[models.User]())`
in `bootstrap/app.go`, and `appauth.RegisterRoutes(r)` in
`routes/web.go` - and says what to add by hand if it cannot find the
spot. Run `migrate` and the flows work.

`wiring.go` builds the controller: it resolves the `web` session guard
(a `StatefulGuard`) from the auth manager, stores registrations on
`models.User` through the `Create` hook - which gets the whole validated
`RegisterRequest`, name included - builds the reset broker over the
default connection, and sends reset links through the default mailer
(the log mailer, until `config/mail.yaml` says otherwise). It is your
code: edit it to change any of that.

The forms and redirects address routes by name (`{{route "login"}}`),
registration refuses an address already in `users` with a validation
message, and "Remember me" issues the guard's remember-me cookie.

## Custom commands

Register them in `bootstrap/app.go`. Commands built on the command base
(`cli.Command`) - what `make:command` scaffolds - are listed directly;
raw Cobra commands go through `WithCobra`:

```go
genesys.Configure().
    WithCommands(myconsole.SyncOrdersCommand()).
    WithCobra(func(app contracts.Application, root *cobra.Command) {
        root.AddCommand(myconsole.ReportCommand(app))
    })
```

`genesys make:command SyncOrders` scaffolds `sync:orders`.

## Project scaffolding

```bash
genesys new myapp      # full project skeleton, APP_KEY already set
genesys upgrade        # upgrade the framework, and add new scaffolding files
genesys key:generate   # a new APP_KEY in .env, without booting the app
```

`genesys new` writes the configuration for every in-process default -
`config/queue.yaml` (the `sync` queue, with a `database` connection
ready), `config/cache.yaml` (`memory`, and `file`), `config/mail.yaml`
(the `log` mailer) - along with `database/schema/`, a `.gitignore` that
keeps the SQLite database out of the repository, and `tests/app_test.go`.

`genesys upgrade` moves the framework dependency to the latest release,
then adds the files a newer project starts with that this one lacks -
`config/queue.yaml`, `config/cache.yaml`, `config/mail.yaml` and
`database/schema/`. A file the project already has is never touched.

## genesys models

Writes the table descriptors for a package of models - see
[Database](database.md#table-descriptors). `--check` writes nothing and
fails when the file is out of date.

## genesys vet

Run from the application's root, `genesys vet` checks the names the
application spells as strings against what they name:

| Check | What |
| --- | --- |
| `route` | `RedirectToRoute`, `RedirectRoute`, `URLFor`, `URL`, `SignedURL` and `TemporarySignedURL` - on the router, the context or a response - `NamedRoute`, the `route.URL`, `route.URLFor`, `route.SignedURL` and `route.TemporarySignedURL` facades and `{{route}}` in a template name a route declared with `.Name` or `Resource`; no name is declared twice in one function |
| `param` | the params a URL call passes as a map literal fill the named route's `{params}`; `http.BindModel`, `BindModelBy`, `auth.AuthorizedModel`, `ctx.Param` and `ctx.ParamInt` name a `{param}` that some route their handler serves declares - inside a form request's methods, a route whose handler validates the request |
| `view` | `ctx.View`, `ViewIn` and the view manager's render calls, `{{template}}`, `{{component}}` and the `layout` in `config/view.yaml` name a template under the views directory |
| `relation` | `With`, `Has`, `WhereHas`, `Load` name a relation; `WithCount` also needs the `<Relation>Count` field; each `rel` tag's keys (`fk`, `ok`, `sk`, the defaults, a `morphTo`'s type and id columns) are columns of the model the loader reads them from, and a `pivot` table is created by a migration |
| `column` | `Where`, `OrderBy`, `Latest`, `FirstWhere` and friends name a column of the queried model; so do `db.Table("checks")` chains on a model's table, the builder a `WhereHas` callback receives, and the column `BindModelBy`, `auth.Authorize` and `auth.AuthorizedModel` bind by |
| `config` | `GetString` and friends - on the config, or the `facades/config` functions - `{{config}}`, `config.Section` and `config.Bind` name a key in `config/*.yaml`; a section with no file that nothing sets is a near miss of one that has; a `config:"..."` tag reads a key its section's file sets |
| `authorize` | `auth.Authorize(..., "post")` sits on a route whose path has `{post}` - inline, or in a helper of your own whose body is `return auth.Authorize(...)` |
| `schedule` | `Cron`, `DailyAt`, `WeeklyOn`, `Between`, `UnlessBetween` and `Timezone` literals parse, as the schedule parses them when the event runs |
| `event` | `Listen("name", ...)` - on a dispatcher, the `facades/event` function or `events.ListenQueued` - names an event the module declares: a `Name()` that returns a literal, or a type's `pkgpath.Type` name |
| `option` | `c.Option`, `c.BoolOption`, `c.IntOption` and `c.Argument` in a command's `Handle` name what the same `cli.Command` literal declares, read the way it is declared: a switch with `BoolOption`, a value with `Option` |
| `rule` | the rules a `validate:"..."` tag, `rule.Custom`, a form request's `Rules() map[string]string` and `ValidateValue` name are go-playground's, the framework's (`unique`, `exists`, `confirmed`, `prohibited`, `date_format`, `after`, `before`) or registered with a literal `RegisterValidation` name in the module; an unknown one panics on the first request it validates |
| `ability` | `ctx.Can`, `ctx.Cannot`, `ctx.Authorize` and the gate's `Allows`, `Denies` and `Authorize` - on the gate or its facade - check an ability the policy registered for the model's type answers, named as the gate names it (`viewAny`, `view_any` and `view-any` are all `ViewAny`) |

```
$ genesys vet
app/http/blog/controller.go:208:29: route "posts.indx" is not declared (route)
app/jobs/weekly_digest.go:31:15: models.Post has no column "publshed_at" (column)
app/http/api/monitors.go:22:54: http.BindModel binds {monitr}, but the route "/monitors/{monitor}/checks" it handles has no such parameter (param)
resources/views/projects/show.html:13:21: component "status_badg" does not exist: there is no components/status_badg in resources/views (view)
```

Paths are printed relative to the directory vet runs in. A name passed
through a generated descriptor (`models.Posts.Slug`) is read as the
name it holds.

It reports only what it can prove. A name computed at run time, a query
over a type parameter, a column qualified with another table, a query
that went through `Builder()` or `Scope()`, a config file that does not
exist and a route inside a group whose prefix is not a constant are all
left alone; a route name set from a variable turns the route checks off,
and an event `Name()` that is not a literal - or a dependency that
imports the events package - turns the event check off, each with a
note. Route names declared in a function that receives its router match
a use under any group prefix.

What each check leaves alone, so as not to guess:

- **Routes.** A router passed into a function is read as unprefixed, so
  an `auth.Authorize` or `BindModel` whose `{param}` lives only in the
  caller's `Prefix(...)` is reported - silence that line. Two
  declarations of one name are reported only inside one function: two
  functions may sit under different name prefixes. A URL call's params
  are checked only when they are a map literal with constant keys and the
  name resolves to one path; a key the path lacks is reported only beside
  a parameter that is missing, since a caller's prefix may declare it.
- **Bindings.** `BindModel` is checked against the routes of the
  innermost function around it that is a route's handler - a method or
  function value, a literal, or a factory such as `home(settings)` - and
  only when that function is referred to nowhere but as a handler. One
  also called directly may run under a route out of sight. A handler
  shared by `/users/{user}` and `/me` may bind only where the parameter
  is there, so a parameter is reported only when none of its routes
  declares it.
- **Queries.** A `db.Table` chain is checked when its table is a
  constant or a descriptor's `TableName()` that a model of the module
  maps to, and it has no join, union, `When`, `Having` or second
  `Table`; any word in a `Select` may be an alias, and is accepted. A
  builder kept in a variable is not followed. In a `WhereHas` callback
  over a pivot or through relation, only names qualified with the related
  table are checked, since the pivot's columns are in scope too, and a
  self-referential relation is left alone.
- **Templates.** Only literal arguments are read; the keys a `dict`
  passes to a component, flash and old-input keys are not checked.
- **Config.** A field whose key the file does not set is reported only
  when the file sets a near miss of it that no field reads (a field may
  rely on its `default` or `env` tag). A section with no file is
  reported only when nothing `Set`s under it, a field of its struct has
  neither tag, and one file's name is within an edit or two of it.
- **Relations.** Pivot tables are checked only when every table a
  migration creates is named by a constant and no migration runs SQL as
  text; through-table keys are not checked.
- **Events.** Listener patterns (`*`) and the events a fake asserts on
  in a test are not checked; nor are the names a dependency dispatches.
- **Options.** Only a `cli.Command` literal whose `Options` and
  `Arguments` are literals and whose `Handle` is a function literal, and
  not one whose handler reaches for `c.Cobra()`.
- **Form requests.** A `ctx.Param` or `BindModel` in a form request's
  method is checked against the routes whose handlers call
  `http.ValidateRequest[T]` for it, and only when every such call names
  `T` itself (not a type parameter) and the method is called nowhere
  else; a form request validated nowhere vet can see is left alone.
- **Rules.** Only literal tags and names are read. A `RegisterValidation`
  whose name is not a literal turns the check off, with a note. A rule a
  dependency registers is not seen: register it in the module, or
  silence the line.
- **Abilities.** Only an ability given as a literal, on an argument
  whose static type is a model with exactly one policy type registered -
  `auth.PolicyFor[M](&P{})` or `auth.RegisterPolicy[M](gate, &P{})` - is
  checked; a name `Gate.Define` registers is the gate's own and is left
  alone. A registration vet cannot name (a type parameter, a policy held
  in an interface) or a `Define` whose name is not a literal turns the
  check off, with a note.

Guard names are checked when the routes register (see
[Authentication](auth.md)). Some names remain strings vet does not check
at all: queue and connection names, notification channels, cache stores,
and the abilities on an API token.

`//genesys:vet-ignore` on a line, or the line before, silences it; in a
template or YAML file, `genesys:vet-ignore` anywhere on the line, in the
file's own comment syntax. The command exits non-zero when it finds
anything.

## Writing a command

A command is a `cli.Command` (package `github.com/genesysflow/go-genesys/console/cli`;
`console.Command` is the same type under another name). It declares its
arguments and options, and talks to the user through a `*cli.Context`.
Keep it in the application's `app/console` package:

```go
package console

import (
    "github.com/genesysflow/go-genesys/console/cli"
    "github.com/genesysflow/go-genesys/container"
)

func ImportOrders() *cli.Command {
    return &cli.Command{
        Name:        "orders:import",
        Description: "Import orders from a CSV",
        Arguments: []cli.Argument{
            {Name: "file", Description: "The CSV to import", Required: true},
        },
        Options: []cli.Option{
            {Name: "dry-run", Description: "Parse without writing"},
            {Name: "chunk", Description: "Rows per batch", Default: "500"},
            {Name: "since", Description: "Only rows after this date", TakesValue: true},
        },
        Handle: func(c *cli.Context) error {
            // The application the command runs in: its services, and
            // the typed configuration bound with WithConfig.
            importer := container.MustResolve[*orders.Importer](c.App())

            if !c.Confirm("Import "+c.Argument("file")+"?", true) {
                c.Line("Aborted.")
                return nil
            }

            c.Table([]string{"File", "Chunk"}, [][]string{
                {c.Argument("file"), c.Option("chunk")},
            })

            rows, err := importer.Read(c.Argument("file"), c.Option("since"))
            if err != nil {
                return err
            }
            return c.WithProgressBar(len(rows), func(advance func()) error {
                for _, row := range rows {
                    if !c.BoolOption("dry-run") {
                        if err := importer.Save(row, c.IntOption("chunk")); err != nil {
                            return err
                        }
                    }
                    advance()
                }
                return nil
            })
        },
    }
}
```

and list it in `bootstrap/app.go`:

```go
genesys.Configure(basePath...).
    WithCommands(appconsole.ImportOrders()).
    Create()
```

An application that registers `console.ConsoleServiceProvider` itself,
without `genesys.Configure`, adds its commands in the provider's
`Commands` hook: `root.AddCommand(appconsole.ImportOrders().Cobra(app))`.

An option with a `Default` takes a value, read with `c.Option` (or
`c.IntOption`); one without is a boolean switch, read with
`c.BoolOption`. An option that takes a value but has no sensible default
says so with `TakesValue`, otherwise `--since 2020-01-01` would parse the
date as a positional argument.

Reading an argument or option the command does not declare -
`c.Option("chunck")` - panics, naming it and the declared ones, as does
reading a boolean with `c.Option` or a value with `c.BoolOption`: it is a
typo in the command, which would otherwise read `""` and carry on as
though the user had left it out.

`c.App()` is the application the command runs in, booted, for resolving
services; `c.Cobra()` the underlying Cobra command, for a flag type the
`Option` shape does not cover.

Output helpers: `Line`, `Linef`, `Info`, `Comment`, `Warn`, `Error`,
`NewLine`, `Table`, `WithProgressBar`. Prompts: `Ask`, `Secret`,
`Confirm`, `Choice`. `c.Call("db:seed")` runs another command.

A command that returns an error fails: the error is printed once, as
`Error: ...` on stderr, and the process exits 1. No usage is printed
under it, except for a mistyped flag or a wrong number of arguments,
which point at `--help`.

Colour is suppressed when output is not a terminal (and under
`NO_COLOR`), so logs stay plain. Prompts honour `--no-interaction` and
take their default, so a command in a cron job never blocks on input that
will not arrive; `Secret` disables terminal echo.
