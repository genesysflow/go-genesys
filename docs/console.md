# Console

## Built-in commands

| Command | Purpose |
|---|---|
| `serve [--port]` | Start the HTTP server |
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
make:controller [-r]   make:model        make:migration
make:middleware        make:provider     make:job
make:event             make:listener [-e] make:seeder
make:request           make:command      make:policy
make:mail              make:notification make:factory
make:resource          make:rule         make:observer
make:cast              make:scope        make:channel
make:exception         make:enum         make:test
make:view              make:component    make:auth
```

Generated files land in the conventional directories (`app/jobs`,
`app/events`, `database/seeders`, ...). `make:view` and `make:component`
take dot-notation names (`users.index`); every other generator takes a
type name. Generated Go is gofmt-formatted and compiles as written.

`make:listener SendReceipt --event OrderShipped` types the listener on
`*events.OrderShipped` from `app/events`, ready for `events.Listen`.
Without `--event` the listener takes any `events.Event`, for registering
by name with `dispatcher.Listen`.

### Authentication scaffolding

`make:auth` writes the login, registration, logout and password-reset
flows - controllers, form requests, routes and views - as ordinary
application code:

```
app/http/auth/controller.go
app/http/auth/requests.go
app/http/auth/routes.go
resources/views/auth/{login,register,forgot_password,reset_password}.html
```

Wire it up where you register routes; the framework does not know your
user model, so registration goes through a `Create` hook:

```go
controller := &auth.Controller{
    Guard: sessionGuard,
    Users: userProvider,
    Create: func(email, hashed string) (genesysauth.Authenticatable, error) {
        user := &models.User{Email: email, Password: hashed}
        return user, database.Create(user)
    },
}
controller.Routes(router)
```

## Custom commands

Register them in `bootstrap/app.go`. Commands built on the command base
(`cli.Command`) are listed directly; raw Cobra commands - what
`make:command` scaffolds - go through `WithCobra`:

```go
genesys.Configure().
    WithCommands(myconsole.SyncOrders()).
    WithCobra(func(app contracts.Application, root *cobra.Command) {
        root.AddCommand(myconsole.ReportCommand(app))
    })
```

`go run . make:command SyncOrders` scaffolds the command file.

## Project scaffolding

```bash
genesys new myapp      # full project skeleton
genesys upgrade        # refresh framework scaffolding
```

## genesys models

Writes the table descriptors for a package of models - see
[Database](database.md#table-descriptors). `--check` writes nothing and
fails when the file is out of date.

## genesys vet

Run from the application's root, `genesys vet` checks the names the
application spells as strings against what they name:

| Check | What |
| --- | --- |
| `route` | `RedirectToRoute`, `URLFor`, `URL`, `NamedRoute` name a route declared with `.Name` or `Resource` |
| `view` | `ctx.View`, `ViewIn` and the view manager's render calls name a template under the views directory |
| `relation` | `With`, `Has`, `WhereHas`, `Load` name a relation; `WithCount` also needs the `<Relation>Count` field |
| `column` | `Where`, `OrderBy`, `Latest`, `FirstWhere` and friends name a column of the queried model |
| `config` | `GetString` and friends, `config.Section` and `config.Bind` name a key in `config/*.yaml` |
| `authorize` | `auth.Authorize(..., "post")` sits on a route whose path has `{post}` |

```
$ genesys vet
app/http/blog/controller.go:208:29: route "posts.indx" is not declared (route)
app/jobs/weekly_digest.go:31:15: models.Post has no column "publshed_at" (column)
```

It reports only what it can prove. A name computed at run time, a query
over a type parameter, a column qualified with a table, a query that
went through `Builder()` or `Scope()`, a config file that does not exist
and a route inside a group whose prefix is not a constant are all left
alone; a route name set from a variable turns the route check off, with
a note. Route names declared in a function that receives its router
match a use under any group prefix. One case it cannot see through: a
router passed into a function is read as unprefixed, so an
`auth.Authorize` whose `{param}` lives only in the caller's `Prefix(...)`
is reported - silence that line.
A guard wrapped in a helper of your own (`can := func(...) { return
auth.Authorize(...) }`) is not followed - the guard's own check at run
time still reports it. `//genesys:vet-ignore` on a line, or the line
before, silences it. The command exits non-zero when it finds anything.

## Writing a command

A command declares its arguments and options, and talks to the user
through a context:

```go
var Import = &console.Command{
    Name:        "orders:import",
    Description: "Import orders from a CSV",
    Arguments: []console.Argument{
        {Name: "file", Description: "The CSV to import", Required: true},
    },
    Options: []console.Option{
        {Name: "dry-run", Description: "Parse without writing"},
        {Name: "chunk", Description: "Rows per batch", Default: "500"},
        {Name: "since", Description: "Only rows after this date", TakesValue: true},
    },
    Handle: func(c *console.Context) error {
        if !c.Confirm("Import "+c.Argument("file")+"?", true) {
            c.Line("Aborted.")
            return nil
        }

        c.Table([]string{"File", "Chunk"}, [][]string{
            {c.Argument("file"), c.Option("chunk")},
        })

        return c.WithProgressBar(len(rows), func(advance func()) error {
            for range rows {
                advance()
            }
            return nil
        })
    },
}

kernel.AddCommand(Import.Cobra(app))
```

An option with a `Default` takes a value; one without is a boolean
switch, read with `c.BoolOption`. An option that takes a value but has no
sensible default says so with `TakesValue`, otherwise `--since 2020-01-01`
would parse the date as a positional argument.

Output helpers: `Line`, `Linef`, `Info`, `Comment`, `Warn`, `Error`,
`NewLine`, `Table`, `WithProgressBar`. Prompts: `Ask`, `Secret`,
`Confirm`, `Choice`. `c.Call("db:seed")` runs another command.

Colour is suppressed when output is not a terminal (and under
`NO_COLOR`), so logs stay plain. Prompts honour `--no-interaction` and
take their default, so a command in a cron job never blocks on input that
will not arrive; `Secret` disables terminal echo.
