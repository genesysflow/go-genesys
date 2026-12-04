# Routing

## Route files

Routes live in `routes/web.go` and `routes/api.go`, and
`bootstrap/app.go` says which is which:

```go
genesys.Configure().
    WithRouting(func(routing *genesys.Routing) {
        routing.Web(routes.Web).   // the web middleware group
            API(routes.API).       // the api group, mounted under /api
            Health("/up")          // 200 {"status":"ok"} for load balancers
    })
```

A route declared as `/posts` in `routes/api.go` answers at `/api/posts`.
`APIPrefix("/v2")` mounts the API elsewhere, and `Then(fn)` registers
routes on the bare router, outside both groups - a fallback, say.

## Basics

```go
router.Get("/", HomeController)
router.Post("/users", StoreUser)
router.Put("/users/{id}", UpdateUser)
router.Delete("/users/{id}", DestroyUser)
router.Any("/ping", Pong)
router.Match([]string{"GET", "POST"}, "/either", Handler)
```

Route parameters are written Laravel's way, `{name}` (optional:
`{name?}`), or Fiber's, `:name`; both register the same route. They are
read with `ctx.Param("name")` / `ctx.ParamInt("name")`.

The upper-case `GET`, `POST`, ... methods remain, and do the same.

## Named routes and URL generation

```go
router.Get("/users/{id}", ShowUser).Name("users.show")

url := router.URL("users.show", map[string]any{"id": 42}) // /users/42

// or via the facade
route.URL("users.show", map[string]any{"id": 42})
```

`URL` returns `""` for a name it does not know. `URLFor` says why
instead - the route is not defined, or which required parameters are
missing - and is what `ctx.RedirectToRoute` and the template helper use:

```go
url, err := router.URLFor("posts.show", map[string]any{"post": post.Slug})
```

### Route names in templates

`{{route "posts.show" (dict "post" .post.Slug)}}` fails the render when
the name is unknown or a parameter is missing, rather than writing an
empty `href`. Applications built with `genesys.Configure` go further:
once the routes are registered, every literal name a template passes to
`route` is checked against them, and the application refuses to start
if any is missing:

```
routes: view: templates link to routes that do not exist:
  posts.create: route "posts.draft" is not defined
```

`genesys vet` makes the same check of route names in Go code
(`RedirectToRoute`, `URLFor`); see [Console](console.md#genesys-vet).

## Groups

Chain the attributes a group shares - URI prefix, name prefix,
middleware - then `Group`:

```go
router.Prefix("/admin").Name("admin.").Middleware(adminOnly).Group(func(r *http.Router) {
    r.Get("/dashboard", Dashboard).Name("dashboard") // /admin/dashboard, admin.dashboard

    r.Prefix("/reports").Name("reports.").Group(func(r *http.Router) {
        r.Get("/", ListReports).Name("index") // /admin/reports, admin.reports.index
    })
})

// Any one attribute starts a group on its own.
router.Middleware(authenticated).Group(func(r *http.Router) { ... })
```

Groups nest, and everything accumulates: a nested group's routes run the
outer group's middleware first. The older form still works:

```go
router.Group("/admin", func(r *http.Router) {
    r.Get("/dashboard", Dashboard)
}, adminMiddleware)
```

## Middleware groups and aliases

```go
kernel.DefineMiddlewareGroup("web", sessionMiddleware, csrfMiddleware)
kernel.AliasMiddleware("auth", auth.Middleware(guard))

kernel.Group("/app", routes, kernel.MiddlewareGroup("web")...)
kernel.GET("/profile", Profile, kernel.Named("auth")...)
```

## Redirects and fallback

```go
router.Redirect("/old", "/new")        // 302
router.Redirect("/legacy", "/new", 301)

// After registering all routes:
router.Fallback(func(ctx *http.Context) error {
    return ctx.Status(404).JSONResponse(map[string]any{"message": "not found"})
})
```

## Route model binding

```go
router.Get("/users/{user}", func(ctx *http.Context) error {
    user, err := http.BindModel[models.User](ctx, "user") // 404 when missing
    if err != nil {
        return err
    }
    return ctx.Resource(user)
})

// Bind by a custom column
post, err := http.BindModelBy[models.Post](ctx, "slug", "slug")
```

The lookup runs under the request's context and skips soft-deleted
rows. A route without the named parameter is a programming error, so it
returns an error naming the route rather than a 404.

## Work after the handler

`ctx.Background` runs a function once the handler has returned, without
holding up the response - though it may start before the client has
received it, so it is no way to order a webhook after the reply. It gets
a context that keeps the request's values but is not cancelled with it.
With tracing on, the work is a span of its own in the request's trace.
A panic or error is logged, and the application waits for unfinished
work (up to `http.BackgroundGrace`, 30 seconds) when it shuts down,
before flushing its traces:

```go
ctx.Background(func(ctx context.Context) error {
    return mailer.Send(receipt) // the response does not wait for it
})
```

Use a queued job for work that must survive a restart. For concurrent
work inside a handler, `task.Run(ctx.Context(), fns...)` waits for every
function. The first error cancels the others, and a panic comes back as
an error.

## JSON responses

```go
ctx.Resource(user)                    // {"data": {...}}
ctx.ResourceWith(users, meta)         // {"data": [...], "meta": {...}}
ctx.Paginated(page)                   // splits a paginator into data and meta
ctx.CreatedResource(user)             // 201 with the same data envelope
ctx.Created(payload)                  // 201, unwrapped
```

`CreatedResource` is the one to reach for after writing a record, so a
client reads `data.*` whether it just created the resource or fetched it.
`Created` sends the body as-is, for a payload that is not a resource -
the plaintext of a freshly issued token, say.

## Redirects that came from the request

`RedirectTo` names a target you chose, so an external one is fine. A
target the request supplied is not:

```go
ctx.Intended("/dashboard")   // where a guest was headed, if it is on this host
ctx.Back("/posts")           // the Referer, if it is on this host
```

The auth middleware records the destination when it sends a guest to the
login page, so `Intended` is what a login handler returns. Writing
`ctx.RedirectTo(ctx.Query("next"))` instead is an open redirect.

## Resource controllers

```go
router.Resource("photos", photoController)      // index/create/store/show/edit/update/destroy
router.APIResource("videos", videoController)   // no create/edit
```

## Subdomain Routing

`Domain` groups routes under a host pattern; `{name}` segments capture
into domain parameters, and non-matching hosts fall through to later
routes on the same path:

```go
router.Domain("{account}.example.com", func(r *http.Router) {
    r.Get("/dashboard", func(ctx *http.Context) error {
        account := http.DomainParam(ctx, "account")
        return ctx.String("Hello, " + account)
    })
})

router.Get("/dashboard", apexDashboard) // example.com keeps working
```

## Request helpers

Inside a handler the context carries the request's identity, so nothing
has to be re-resolved:

```go
func Show(ctx *http.Context) error {
    user, ok := http.UserAs[models.User](ctx)  // set by auth.Middleware
    sess := ctx.Session()                      // nil without session middleware
    email := ctx.Old("email")                  // input flashed last request

    if ctx.RouteIs("users.*") {
        // ctx.Route() / ctx.RouteName() describe the matched route
    }
    _ = user
    _ = ok
    _ = sess
    _ = email
    return nil
}
```

`http.UserAs` is the typed way to the authenticated user; applications
usually wrap it once - see [Retrieving the authenticated
user](auth.md#retrieving-the-authenticated-user).

## Redirects

```go
ctx.RedirectTo("/dashboard").Send()
ctx.RedirectToRoute("users.show", map[string]any{"user": 42}).Send()

ctx.Back("/users/create").
    WithErrors(err).      // map[string][]string, *errors.ValidationError, or any error
    WithInput().          // repopulates the form; password fields are dropped
    With("status", "Saved!").
    Status(303).
    Send()
```

`Back` honours the `Referer` only when it points at this host, so a
handler redirecting back is never an open redirect. Flashed values are
read back with `ctx.Errors()`, `ctx.Old()`, and the session, and are
shared with views automatically.
