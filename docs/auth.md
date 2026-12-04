# Authentication & Authorization

## User model

Any model can be authenticated by implementing two methods:

```go
type User struct {
    database.Model
    Email    string `db:"email" json:"email"`
    Password string `db:"password" json:"-"`
    ApiToken string `db:"api_token" json:"-"`
}

func (u *User) GetAuthIdentifier() any  { return u.ID }
func (u *User) GetAuthPassword() string { return u.Password }
```

## Wiring

In `bootstrap/app.go`, `WithAuth` names where users come from, and
`WithPolicies` binds each policy to the model it governs:

```go
genesys.Configure(basePath...).
    WithAuth(auth.NewORMUserProvider[models.User]()).
    WithPolicies(
        auth.PolicyFor[models.Post](&policies.PostPolicy{}),
        auth.PolicyFor[models.Comment](&policies.CommentPolicy{}),
    ).
    WithMiddleware(func(m *genesys.Middleware) {
        // Who is reading, and the gate for ctx.Can, on every request.
        m.Append(auth.ResolveUsers(), auth.ShareGate())
    }).
    Create()
```

The `AuthServiceProvider` the builder registers sets up the guards, each
named by a constant:

| Guard | Constant | Authenticates with |
| --- | --- | --- |
| `"web"` (the default) | `auth.GuardWeb` | the session - a browser signed in with `Attempt` |
| `"api"` | `auth.GuardAPI` | the user model's own token column (`api_token`), when the user provider implements `auth.TokenUserProvider` - the ORM provider does |
| `"sanctum"` | `auth.GuardSanctum` | a personal access token issued by the `*auth.TokenRepository` (see [API tokens](#api-tokens)); registered once a database connection exists |

Personal access tokens are checked by `"sanctum"`, not `"api"`: a route
for them is `auth.Authenticated(auth.Options{Guard: auth.GuardSanctum})`.

Name a guard by its constant. A guard name no provider registered - in
`auth.Authenticated`, `auth.Guest`, `auth.ResolveUsers`, or the
provider's `DefaultGuard` - stops `serve` and `route:list` rather than
answering every guarded request with a 500:

```
routes: auth.Authenticated: auth: guard [wbe] is not registered (registered: api, web)
```

So does `"sanctum"` in an application with no database, and a route
guarded by `auth.Authorize` or `auth.AuthorizeAny` with a policy that is
not registered for its model. The check runs when the route files
register through the route provider, as `serve`, `route:list` and
`apptest.Boot` all do; middleware built anywhere else finds out on its
first request.

The session guard needs the session, which the HTTP kernel starts from
the registered `SessionServiceProvider` (see [Sessions](sessions.md)).

A policy `WithPolicies` cannot register - an ability with the wrong
signature, or one that takes another model than the one it is bound to
- stops the application at boot. To do more with the gate - `Before`
hooks, abilities defined by closure - resolve it in a service provider's
`Boot`:

```go
func (p *AppServiceProvider) Boot(app contracts.Application) error {
    gate := container.MustResolve[*auth.Gate](app)
    gate.Before(func(user auth.Authenticatable, ability string, args ...any) *bool {
        ...
    })
    return nil
}
```

An application that registers its providers itself passes
`&providers.AuthServiceProvider{UserProvider: auth.NewORMUserProvider[models.User]()}`
to `app.Register`, and its policies with `auth.RegisterPolicy` in a
provider's `Boot`.

## Logging in and out

```go
kernel.POST("/login", func(ctx *http.Context) error {
    user, err := authfacade.Attempt(ctx, map[string]any{
        "email":    ctx.Input("email"),
        "password": ctx.Input("password"),
    })
    if err != nil {
        return errors.Unauthorized("Invalid credentials")
    }
    return ctx.Resource(user)
})

kernel.POST("/logout", func(ctx *http.Context) error {
    return authfacade.Logout(ctx)
})
```

`Attempt` verifies the bcrypt hash (with a timing-safe miss path) and
regenerates the session ID on login to prevent fixation.

## Protecting routes

```go
guard := authfacade.Guard()          // default guard
api := authfacade.Guard(auth.GuardSanctum) // named guard

kernel.GET("/profile", Profile, auth.Middleware(guard))

// Browser apps: redirect instead of 401
auth.Middleware(guard, auth.MiddlewareOptions{RedirectTo: "/login"})

// Keep authenticated users away from /login
auth.GuestMiddleware(guard, "/dashboard")
```

A public page often still needs to know who is reading it - to greet
them, to show an edit link, to let a policy see a draft its author is
entitled to. `ResolveUser` puts the user on the context when there is
one and lets the request through when there is not:

```go
router.Use(auth.ResolveUser(guard))
```

Guarding a route is still `auth.Middleware`'s job. A user another
middleware already resolved is left alone, so this composes with a
test's acting user.

Inside handlers:

```go
user := authfacade.User(ctx)   // nil when guest
id := authfacade.ID(ctx)
if authfacade.Check(ctx) { ... }
```

### Guards that find their own services

`auth.Middleware` and friends take the guard and the gate as arguments,
so a route file has to resolve them first. The typed forms resolve them
from the application on the first request - per application, so tests
that boot several each get their own:

```go
r.Middleware(auth.Authenticated(auth.Options{RedirectTo: "/login"})).Group(func(r *http.Router) {
    r.Get("/drafts", posts.Drafts)
})
r.Get("/login", login.Show, auth.Guest("/drafts"))

// Every request: who is reading, and the gate for ctx.Can.
m.Append(auth.ResolveUsers(), auth.ShareGate())
```

`Authenticated` takes `auth.Options{Guard: auth.GuardSanctum}` - or
`auth.GuardAPI`, `auth.GuardWeb` - for a named guard. A guard that does
not exist is a 500 naming it, not an open route.

## Retrieving the authenticated user

The guard stashes the user on the context, and there are four ways to
read it back - from the rawest to the one an application should use.

`ctx.User()` is the value itself, as `any`:

```go
user := ctx.User()          // any, nil for a guest
if ctx.HasUser() { ... }
```

`auth.UserFrom(ctx)` narrows that to `auth.Authenticatable`, nil for a
guest - enough when all you need is the identifier:

```go
if user := auth.UserFrom(ctx); user != nil {
    post.AuthorID = user.GetAuthIdentifier()
}
```

Do not type-assert the result. It panics on the request where it matters
most, the one from someone who is not signed in:

```go
user := auth.UserFrom(ctx).(*models.User)   // panics for a guest
```

`http.UserAs` is the typed accessor. It is two-value and never panics:

```go
user, ok := http.UserAs[models.User](ctx)
if !ok {
    return ctx.Unauthorized()
}
```

Wrap it once in your models package and handlers stop naming the type
parameter at all. This is the application's `$request->user()`:

```go
// app/models/current_user.go
package models

// CurrentUser returns the signed-in user, or nil for a guest.
func CurrentUser(ctx *http.Context) *User {
    user, _ := http.UserAs[User](ctx)
    return user
}

// AsUser narrows an auth.Authenticatable - what gates, policies and the
// password broker are handed - to *User. ok is false for a guest and for
// a user model this application does not own.
func AsUser(user auth.Authenticatable) (*User, bool) {
    account, ok := user.(*User)
    if !ok || account == nil {
        return nil, false
    }
    return account, true
}
```

Call sites then read like Laravel's:

```go
func (c *Controller) Drafts(ctx *http.Context) error {
    user := models.CurrentUser(ctx)
    // ...
}

func (p *PostPolicy) Publish(user auth.Authenticatable, post *models.Post) bool {
    editor, ok := models.AsUser(user)
    return ok && editor.IsEditor()
}
```

### Why not `ctx.User()` returning `*models.User` directly?

`http.Context` is defined in the framework and cannot name your
application's model. Go has no type parameters on methods, so the typed
accessor has to be a function rather than a method, and making `Context`
generic would put the user type in every handler, middleware and router
signature in the program. The narrowing therefore belongs to the
application - one line, in one file - which is what Laravel does
implicitly when `$request->user()` hands back your `App\Models\User`.

## Token guard

The `"api"` guard (`auth.GuardAPI`): clients send
`Authorization: Bearer <token>`, and the ORM provider matches it against
the user's `api_token` column (configurable via `TokenField`). For
personal access tokens - several per user, each with abilities - use the
`"sanctum"` guard instead (see [API tokens](#api-tokens)).

## Gates

```go
gate.Define("update-post", func(user auth.Authenticatable, args ...any) bool {
    post := args[0].(*models.Post)
    return post.AuthorID == user.GetAuthIdentifier()
})

gate.Before(func(user auth.Authenticatable, ability string, args ...any) *bool {
    if isAdmin(user) {
        yes := true
        return &yes // admins may do anything
    }
    return nil // fall through to the ability
})

if gate.Allows(user, "update-post", post) { ... }
if err := gate.Authorize(user, "update-post", post); err != nil {
    return err // 403
}
```

Generate policy scaffolds with `genesys make:policy Post`.

## Remember Me

`Remember`/`AttemptRemember` issue an HttpOnly `id|token` cookie backed
by a `remember_token` column (the ORM provider implements this
automatically). When the session is gone the guard logs the user back in
from the cookie; `Logout` expires the cookie and cycles the token so
stale cookies die everywhere:

```go
guard.AttemptRemember(ctx, map[string]any{
    "email":    email,
    "password": password,
})
```

## Password Reset

The broker issues single-use, hashed, throttled, expiring tokens over a
`password_reset_tokens (email, token, created_at)` table:

```go
broker := auth.NewPasswordBroker(conn.Driver(), conn, "")

token, err := broker.CreateToken(email)   // ErrResetThrottled when too soon
// mail the link containing token ...

err = broker.Consume(email, token, func() error {
    hashed, _ := hash.Make(newPassword)
    return users.UpdatePassword(email, hashed)
}) // token survives when the callback fails; deleted on success
```

The scaffolded login is rate-limited, keyed by address as well as IP so
one attacker cannot lock every account out and one office NAT is not one
bucket. Pass the application's cache store so the limit survives a
restart and holds across instances - set `Limiter` where the generated
`wiring.go` builds the controller:

```go
return &Controller{
    Guard:   stateful,
    Limiter: cacheStore,
    // ...
}, nil
```

`make:auth` scaffolds the whole flow into `app/http/auth`, wired in:
`routes/web.go` calls `appauth.RegisterRoutes(r)`, and `New` in the
generated `wiring.go` builds the controller from the `"web"` guard
`WithAuth` turns on. The framework does not know your user model or how
you send mail, so hooks on the controller do the parts that are yours,
and `wiring.go` is where to change them:

```go
return &Controller{
    Guard: stateful,
    Users: genesysauth.NewORMUserProvider[models.User](),

    // Registration: the validated form, so the name is kept too.
    Create: func(req *RegisterRequest, hashed string) (genesysauth.Authenticatable, error) {
        user := &models.User{Name: req.Name, Email: req.Email, Password: hashed}
        return user, database.Create(user)
    },

    Passwords: genesysauth.NewPasswordBroker(connection.Driver(), connection, ""),

    // The reset link, mailed through the default mailer - the log
    // mailer, by default, so it lands in the log.
    SendLink: func(email, token string) error {
        path, err := router.URLFor("password.reset")
        if err != nil {
            return err
        }
        link := appURL + path + "?token=" + url.QueryEscape(token) + "&email=" + url.QueryEscape(email)
        return mailfacade.Send(mail.NewMessage().
            To(email).
            Subject("Reset your password").
            HTML(`<p><a href="` + html.EscapeString(link) + `">Choose a new password</a></p>`))
    },

    UpdatePassword: func(user genesysauth.Authenticatable, hashed string) error {
        account, ok := user.(*models.User)
        if !ok {
            return errNotOurUser
        }
        account.Password = hashed
        return database.Update(account)
    },
}, nil
```

Replace `SendLink`'s message with a mailable of your own when the reset
mail needs your layout.

The registration form refuses an address already registered with a
message (`rule.Unique` in `RegisterRequest.Rules`), and the login form's
"remember me" box calls the guard's `Remember`, which needs the users
table's `remember_token` column - the generated migration adds it.

`UpdatePassword` runs inside `Consume`, so a token is spent only when
the password it was issued for was actually changed.

## Email Verification

Temporary signed links bind a user id to a hash of their email:

```go
verifier := auth.NewEmailVerifier([]byte(env.Require("APP_KEY")))
link, _ := verifier.VerificationURL("https://app.test/email/verify", user.ID, user.Email)

// In the verify handler:
id, err := verifier.Parse(fullRequestURL)     // signature + expiry
user := findUser(id)
err = verifier.Confirm(fullRequestURL, user.Email)
```

## Policies

A policy is a struct whose methods are the abilities. Method names map to
ability names by kebab-casing, so `ViewAny` answers `"view-any"`:

```go
type PostPolicy struct{}

func (p *PostPolicy) ViewAny(user auth.Authenticatable) bool { return user != nil }
func (p *PostPolicy) View(user auth.Authenticatable, post *models.Post) bool { return true }
func (p *PostPolicy) Create(user auth.Authenticatable) bool { return user != nil }
func (p *PostPolicy) Update(user auth.Authenticatable, post *models.Post) bool {
    return post.AuthorID == user.GetAuthIdentifier()
}

// With the builder:
genesys.Configure().WithPolicies(auth.PolicyFor[models.Post](&PostPolicy{}))

// Or on a gate you hold:
auth.RegisterPolicy[models.Post](gate, &PostPolicy{})
```

The gate then answers by model type:

```go
gate.Allows(user, "update", post)                  // -> PostPolicy.Update
auth.AllowsFor[models.Post](gate, user, "create")  // no instance to act on
```

As route middleware, `Can` loads the model from the route parameter by
primary key, and `CanBy` by any other column - a slug, a uuid, an email:

```go
router.PUT("/posts/:post", Update).
    Middleware(auth.Can[models.Post](gate, "update", "post"))

router.PUT("/posts/:post", Update).
    Middleware(auth.CanBy[models.Post](gate, "update", "post", "slug"))
```

A model that does not exist is a 404, decided before the policy is asked
about a model that is not there; a denied ability is a 403.

Decisions follow Laravel's order: before hooks, then an explicitly
defined ability, then the policy. Anything unanswered is denied.

Registration rejects a bool-returning method whose arguments are wrong -
that typo would otherwise deny silently for the life of the application -
and a policy whose abilities take another model than the one it is
registered for: `auth.RegisterPolicy[models.Project](gate, &TaskPolicy{})`,
with `TaskPolicy.Update` taking a `*models.Task`, is an error, since no
check on a project could ever reach it.
Methods that do not return a bool are helpers and are left alone.
`auth.PolicyAbilities[models.Post](gate)` lists what resolved.

## Authorizing a request

`auth.GateMiddleware(gate)` binds the gate to every request, after
whatever sets the user:

```go
kernel.Use(auth.Middleware(guard), auth.GateMiddleware(gate))
```

Handlers and views then ask directly:

```go
func Update(ctx *http.Context) error {
    post, err := http.BindModel[models.Post](ctx, "post")
    if err != nil {
        return err
    }
    if err := ctx.Authorize("update", post); err != nil {
        return err // 403
    }
    ...
}
```

```html
{{if .gate.Allows "update" .post}}<a href="...">Edit</a>{{end}}
```

With no gate bound, `ctx.Can` denies: a forgotten middleware fails closed
rather than authorizing by accident.

Routes can be guarded directly, loading the model from the route
parameter (a missing one is a 404, a denial a 403):

```go
router.PUT("/posts/:post", UpdatePost).
    Middleware(auth.Can[models.Post](gate, "update", "post"))

router.Post("/posts", StorePost).
    Middleware(auth.CanAny[models.Post](gate, "create"))
```

### Abilities named by their policy method

The ability strings above - `"update"`, `"create"` - are derived from the
policy's method names, so a typo compiles and then denies everyone. The
typed forms name the ability by the method itself:

```go
r.Put("/posts/{post}", posts.Update, auth.Authorize((*policies.PostPolicy).Update, "post"))
r.Get("/posts/{post}/edit", posts.Edit, auth.Authorize((*policies.PostPolicy).Update, "post", "slug"))
r.Post("/posts", posts.Store, auth.AuthorizeAny((*policies.PostPolicy).Create))

// In a handler:
if err := auth.Ensure(ctx, (*policies.PostPolicy).View, post); err != nil {
    return err // 403
}
if auth.Allows(ctx, (*policies.PostPolicy).Delete, post) { ... }
if auth.AllowsAny(ctx, (*policies.PostPolicy).Create) { ... }
```

The model type comes from the method's signature, the gate from the
application, and Before hooks still answer first. Mistakes that used to
look like an ordinary 403 are reported as 500s naming the problem: a
policy that is not the one registered for the model, a method the gate
does not know, or a route without the `{post}` parameter the guard binds.
Passing a closure instead of a method panics where the route is
declared, since there is no method name to derive the ability from.

`Authorize` has loaded the model to ask the policy about it. The handler
takes that one rather than query for it a second time:

```go
func Update(ctx *http.Context) error {
    post, err := auth.AuthorizedModel[models.Post](ctx, "post")
    if err != nil {
        return err
    }
    ...
}
```

On a route `Authorize` did not guard, `AuthorizedModel` loads the model
the way `http.BindModel` does (`AuthorizedModel[M](ctx, "post", "slug")`
binds on a column, as `BindModelBy` does), a missing one being a 404.

## API tokens

Personal access tokens, in the shape Sanctum stores them. Create the
table from a migration:

```go
func (m *CreateTokensTable) Up(builder *schema.Builder) error {
    return auth.CreatePersonalAccessTokensTable(builder)
}
```

The `AuthServiceProvider` registers a `*auth.TokenRepository` (and the
`"sanctum"` guard, `auth.GuardSanctum`, that checks its tokens) once a
database connection exists:

```go
repository := container.MustResolve[*auth.TokenRepository](app)

plaintext, token, err := repository.Create(user, "cli", []string{"posts:read"}, nil)
// plaintext is the only time the token exists; the database holds a hash
```

Only the SHA-256 of the secret is stored and the comparison is
constant-time, so a leaked database hands over nothing usable and a wrong
token cannot be narrowed down by timing.

```go
r.Middleware(auth.Authenticated(auth.Options{Guard: auth.GuardSanctum})).Group(func(r *http.Router) {
    r.Get("/api/posts", ListPosts, auth.RequireAbility("posts:read"))
})
```

The guard is `"sanctum"`; `"api"` is the `api_token` column guard above,
and does not know personal access tokens.

Inside a handler, `auth.TokenFrom(ctx)` returns the token that
authenticated the request, with `Can`/`Cannot` for its abilities. Other
repository operations: `Revoke`, `RevokeAll` (sign out everywhere),
`ListFor`, and `PruneExpired`.

A token records its owner polymorphically. `tokenable_type` holds the
model's table name, the same value every other polymorphic column in the
framework stores, so moving the model to another package does not orphan
the tokens already issued.

An API authenticated by bearer token needs no CSRF protection - without
a cookie there is no cross-site request to forge - so exempt it:

```go
middleware.CSRF(middleware.CSRFConfig{
    Secret: secret,
    Except: []string{"/api/"},
})
```

The exemption is a path prefix, and an exempt path still gets a token
issued, so a form rendered by one can post to a guarded path.
