# Testing

Go-Genesys ships a Laravel-style HTTP test DSL and fakes for the queue,
events, and mail, so feature tests read like the code they exercise.

## HTTP tests

`http.NewTestCase` drives requests through a kernel and asserts on the
response:

```go
func TestUsersEndpoint(t *testing.T) {
    kernel := setupApp(t)
    tc := http.NewTestCase(t, kernel)

    tc.Get("/users").
        AssertOK().
        AssertJsonPath("data.0.name", "Ada").
        AssertJsonCount("data", 2)

    tc.Post("/users", map[string]any{"name": "Carol"}).
        AssertCreated().
        AssertJsonPath("name", "Carol")

    tc.Post("/users", map[string]any{}).
        AssertValidationError("name")

    tc.WithToken("secret").Get("/me").AssertOK()
}
```

Available assertions: `AssertStatus/OK/Created/NoContent/BadRequest/
Unauthorized/Forbidden/NotFound/Unprocessable`, `AssertRedirect`,
`AssertHeader`, `AssertSee`/`AssertDontSee`, `AssertJson` (top-level
subset), `AssertJsonPath` (dot paths with array indices),
`AssertJsonCount`, and `AssertValidationError`. All are chainable.

`tc.PostForm` sends a form body, encoding keys and values, so a field
carrying a space or an ampersand arrives as it was written.

A browser states what it accepts, and the framework reads that to decide
between an HTML redirect and a JSON error body. A test driving an HTML
site has to say the same thing, or it exercises the API's behaviour by
accident:

```go
tc := http.NewTestCase(t, kernel).WithHeader("Accept", "text/html")
```

A failed `AssertStatus` or `AssertSee` prints the body: the whole of it
up to 4 KB, and for a longer HTML page its `<main>` (or `<body>`), so the
failure shows the page's content rather than its stylesheets.

### Booting the application: `testutil/apptest`

The most useful HTTP test boots the real application - every provider,
the real routes, the real middleware - against a throwaway database,
rather than assembling a kernel of its own. A test that wires the
application up itself can pass on wiring the application does not have.
`apptest.Boot` does that, building the kernel with the same function
`serve` and `route:list` use (`providers.HTTPKernel`):

```go
import "github.com/genesysflow/go-genesys/testutil/apptest"

func TestDrafts(t *testing.T) {
    app := apptest.Boot(t, bootstrap.App)

    app.Browser().Get("/drafts").AssertRedirect("/login")
    app.HTTP().Get("/api/posts").AssertOK()
}
```

What `Boot` does:

- Finds the application root - the nearest directory above the test's
  working directory holding a `go.mod` - and passes it to `create`.
- Sets, for the test only, `APP_ENV=testing`, `LOG_LEVEL=error` (no
  request log in the test output), `SESSION_DRIVER=memory`, a fixed
  `APP_KEY`, and `DB_CONNECTION=sqlite` with `DB_DATABASE` naming a private
  in-memory database. `apptest.WithEnv(key, value)` overrides any of them;
  they are set before the application is created, so `.env` cannot.
- Boots the application and runs its migrations
  (`apptest.WithoutMigrations()` skips them). If the configured database
  is not the private one - a `config/database.yaml` that does not read
  `DB_CONNECTION` and `DB_DATABASE` - the test fails rather than run
  against your development database.
- Points the default mailer, the mail facade and the notification mailer
  at `app.Mail` (an `*mail.ArrayMailer`), and makes `app.Queue` (an
  `*queue.MemoryQueue`) the default queue connection:
  `queue.NewWorker(app.Queue).Drain()` runs what was queued.
- Builds the HTTP kernel exactly as `serve` does: the `"router"` behind
  `{{route}}`, the `route` facade and `*http.Kernel` are bound, and a route
  file that fails - a template naming a route that does not exist, a
  panic - fails the test.
- Lowers the bcrypt cost to its minimum, once per test binary.

`app.HTTP()` is a fresh client that asks for JSON. `app.Browser()` is a
fresh client that asks for HTML and submits forms the way a browser does:
with the CSRF token the last page it fetched set, and that page as the
`Referer`. Fetch the page holding the form first, as a reader would:

```go
browser := app.Browser()
browser.Get("/posts/new").AssertOK()
browser.PostForm("/posts", map[string]string{"title": "Hello"}).AssertRedirect()

browser.WithoutCSRF().PostForm("/posts", nil).AssertForbidden()
```

`Boot` uses `t.Setenv`, so a test calling it cannot be parallel. An
application that shares its `go.mod` with others (a monorepo, the
framework's own `example/`) passes its root itself:

```go
app := apptest.Boot(t, func(...string) *foundation.Application {
    return bootstrap.App(root)
})
```

`example/tests/harness_test.go` is a worked example.

## Queue fakes

`queue.NewFake` records dispatches without running jobs:

```go
fake := queue.NewFake()
manager.Register("sync", fake) // or swap via the facade

svc.RegisterUser(...)

queue.AssertPushed[SendWelcomeEmail](t, fake, func(j *SendWelcomeEmail) bool {
    return j.Email == "ada@example.com"
})
queue.AssertNotPushed[ChargeCard](t, fake)
fake.AssertPushedCount(t, 1)
```

## Event fakes

`dispatcher.Fake()` suppresses listeners and records what fired:

```go
dispatcher.Fake()

svc.PlaceOrder(...)

dispatcher.AssertDispatched(t, "order.placed")
events.AssertDispatchedEvent[*OrderPlaced](t, dispatcher, func(e *OrderPlaced) bool {
    return e.Total == 100
})
dispatcher.Unfake() // resume delivery
```

## Mail fakes

The array mailer captures messages and asserts on them:

```go
mailer := mail.NewArrayMailer(mail.Config{FromAddress: "app@example.com"})

svc.SendReceipt(...)

mailer.AssertSentTo(t, "ada@example.com")
mailer.AssertSent(t, func(m *mail.Message) bool {
    return m.GetSubject() == "Receipt"
})
```

## Fake data

`support/faker` generates realistic values for factories and seeders,
deterministic when seeded:

```go
fake := faker.NewSeeded(42)

userFactory := database.NewFactory(func(i int) *User {
    return &User{Name: fake.Name(), Email: fake.Email()}
})
users, _ := userFactory.Create(50)
```

## Authenticating a test

`ActingAs` authenticates a test case's requests as a user without driving
the login form. It goes through the guards: the session guard, the token
guards and the personal access token guard all report the user, so a route
behind `auth.Authenticated()` lets the request in, and `ctx.User()` is the
user in the handler.

```go
user, _ := factories.Users.CreateOne()

tc := app.Browser()
tc.ActingAs(user).Get("/dashboard").AssertOK()
tc.ActingAsGuest().Get("/dashboard").AssertRedirect("/login")
```

Under a personal access token guard, `ActingAs` holds a token with every
ability; `ActingAsToken` holds one with exactly the abilities given, so
`auth.RequireAbility` can be tested:

```go
app.HTTP().ActingAsToken(user, "posts:read").Delete("/api/posts/1").AssertForbidden()
```

Only the test case that called `ActingAs` is authenticated - another client
on the same kernel stays a guest - and nothing outside a test can claim
the user: the mark lives where only the test case can put it.
`http.ActingUser(ctx)` reads it, for a custom guard that should honour it.

## Sessions across requests

The test case keeps a cookie jar, so a session survives a redirect the
way a browser's would:

```go
tc.Post("/login", map[string]string{"email": "...", "password": "..."}).AssertRedirect("/")
tc.Get("/dashboard").AssertOK()   // same session

tc.FlushCookies()                 // isolate what follows
```

## Database assertions

```go
import "github.com/genesysflow/go-genesys/testutil/dbtest"

dbtest.AssertDatabaseHas(t, "users", map[string]any{"email": "ada@example.com"})
dbtest.AssertDatabaseMissing(t, "users", map[string]any{"email": "gone@example.com"})
dbtest.AssertDatabaseCount(t, "users", 3)
dbtest.AssertSoftDeleted(t, "posts", map[string]any{"id": post.ID})
dbtest.AssertNotSoftDeleted(t, "posts", map[string]any{"id": post.ID})
```

A missing table or connection is reported rather than read as "no
matching row", which would turn a setup mistake into a passing assertion.

## Freezing time

`clock.Freeze(t)` stops the framework's clock until the test ends, and
`Travel` moves it. Timestamps, cache and session expiries, tokens,
signed URLs and delayed jobs all read it, so nothing has to sleep:

```go
now := clock.Freeze(t)
tc.Post("/trials", nil).AssertCreated()
now.Travel(15 * 24 * time.Hour)
tc.Get("/dashboard").AssertRedirect("/billing")
```

Read `clock.Now()` in application code that should follow it. The
clock is process-wide, so a test that freezes it must not run with
`t.Parallel()`. Redis and the database enforce their own TTLs on their
own clocks.

## More response assertions

```go
tc.Get("/me").
    AssertOK().
    AssertJsonPath("data.email", "ada@example.com").
    AssertJsonMissing("data.password").
    AssertHeaderMissing("X-Debug").
    AssertCookie("genesys_session", tc.Cookie("genesys_session")).
    AssertLocationContains("/users/")
```
