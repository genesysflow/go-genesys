package http

import (
	"io"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// send drives one request through a router's Fiber app and returns the
// status and body.
func send(t *testing.T, app *fiber.App, method, path string) (int, string) {
	t.Helper()
	resp, err := app.Test(httptest.NewRequest(method, path, nil), fiber.TestConfig{Timeout: 0})
	require.NoError(t, err)
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func TestLaravelVerbsRegisterRoutes(t *testing.T) {
	app := newTestApp()
	router := NewRouter(&mockApplication{}, app)

	answer := func(text string) HandlerFunc {
		return func(ctx *Context) error { return ctx.String(text) }
	}
	router.Get("/thing", answer("get"))
	router.Post("/thing", answer("post"))
	router.Put("/thing", answer("put"))
	router.Patch("/thing", answer("patch"))
	router.Delete("/thing", answer("delete"))
	router.Options("/thing", answer("options"))

	for _, method := range []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"} {
		status, body := send(t, app, method, "/thing")
		assert.Equal(t, 200, status, method)
		assert.Equal(t, map[string]string{
			"GET": "get", "POST": "post", "PUT": "put",
			"PATCH": "patch", "DELETE": "delete", "OPTIONS": "options",
		}[method], body)
	}
}

func TestBracePlaceholdersMatchAndGenerate(t *testing.T) {
	app := newTestApp()
	router := NewRouter(&mockApplication{}, app)

	router.Get("/posts/{post}/comments/{comment}", func(ctx *Context) error {
		return ctx.String(ctx.Param("post") + "/" + ctx.Param("comment"))
	}).Name("posts.comments.show")

	status, body := send(t, app, "GET", "/posts/hello-world/comments/7")
	assert.Equal(t, 200, status)
	assert.Equal(t, "hello-world/7", body)

	// URL generation reads the same placeholders, whichever way the route
	// was written.
	assert.Equal(t, "/posts/hello-world/comments/7",
		router.URL("posts.comments.show", map[string]any{"post": "hello-world", "comment": 7}))
}

func TestNormalizePath(t *testing.T) {
	cases := map[string]string{
		"/":                         "/",
		"/posts/:post":              "/posts/:post",
		"/posts/{post}":             "/posts/:post",
		"/posts/{post}/{page?}":     "/posts/:post/:page?",
		"/users/{user_id}/edit":     "/users/:user_id/edit",
		"/files/{not a param}":      "/files/{not a param}",
		"/unclosed/{post":           "/unclosed/{post",
		"/empty/{}":                 "/empty/{}",
		"/mixed/:a/{b}/:c":          "/mixed/:a/:b/:c",
		"/adjacent/{a}{b}":          "/adjacent/:a:b",
		"/regex/:id<regex(\\d{3})>": "/regex/:id<regex(\\d{3})>",
		"/count/{3}":                "/count/{3}",
		"/{slug}/:id<regex(a{2})>":  "/:slug/:id<regex(a{2})>",
	}
	for in, want := range cases {
		assert.Equal(t, want, normalizePath(in), in)
	}
}

func TestRouteRegistrarGroupsPrefixNameAndMiddleware(t *testing.T) {
	app := newTestApp()
	router := NewRouter(&mockApplication{}, app)

	tag := func(label string) MiddlewareFunc {
		return func(ctx *Context, next func() error) error {
			ctx.FiberCtx().Append("X-Trail", label)
			return next()
		}
	}

	router.Prefix("/admin").Name("admin.").Middleware(tag("admin")).Group(func(r *Router) {
		r.Get("/users/{user}", func(ctx *Context) error {
			return ctx.String("user " + ctx.Param("user"))
		}).Name("users.show")

		// Groups nest: prefixes, names and middleware all accumulate.
		r.Prefix("/reports").Name("reports.").Middleware(tag("reports")).Group(func(r *Router) {
			r.Get("/", func(ctx *Context) error { return ctx.String("reports") }).Name("index")
		})
	})

	// Each attribute also starts a group on its own.
	router.Name("public.").Group(func(r *Router) {
		r.Get("/about", func(ctx *Context) error { return ctx.String("about") }).Name("about")
	})
	router.Middleware(tag("solo")).Group(func(r *Router) {
		r.Get("/solo", func(ctx *Context) error { return ctx.String("solo") })
	})

	resp, err := app.Test(httptest.NewRequest("GET", "/admin/reports/", nil), fiber.TestConfig{Timeout: 0})
	require.NoError(t, err)
	body, _ := io.ReadAll(resp.Body)
	assert.Equal(t, "reports", string(body))
	assert.Equal(t, "admin, reports", resp.Header.Get("X-Trail"), "outer group's middleware runs first")

	status, body2 := send(t, app, "GET", "/admin/users/42")
	assert.Equal(t, 200, status)
	assert.Equal(t, "user 42", body2)

	assert.Equal(t, "/admin/users/42", router.URL("admin.users.show", map[string]any{"user": 42}))
	assert.Equal(t, "/admin/reports/", router.URL("admin.reports.index"))
	assert.Equal(t, "/about", router.URL("public.about"))
	assert.Nil(t, router.NamedRoute("users.show"), "the name carries the group's prefix")

	resp, err = app.Test(httptest.NewRequest("GET", "/solo", nil), fiber.TestConfig{Timeout: 0})
	require.NoError(t, err)
	assert.Equal(t, "solo", resp.Header.Get("X-Trail"))

	// Grouped routes are listed like any other, for route:list.
	var paths []string
	for _, route := range router.Routes() {
		paths = append(paths, route.GetPath())
	}
	assert.ElementsMatch(t, []string{"/admin/users/:user", "/admin/reports/", "/about", "/solo"}, paths)
}

func TestClassicGroupInheritsNamePrefix(t *testing.T) {
	app := newTestApp()
	router := NewRouter(&mockApplication{}, app)

	// The older Group(prefix, fn, middleware...) nested inside a named
	// group keeps the name prefix, as a nested Laravel group would.
	router.Name("api.").Group(func(r *Router) {
		r.Group("/v1", func(v1 *Router) {
			v1.Get("/ping", func(ctx *Context) error { return ctx.String("pong") }).Name("ping")
		})
	})

	assert.Equal(t, "/v1/ping", router.URL("api.ping"))
}

func TestURLForReportsWhatWouldBreakTheLink(t *testing.T) {
	router := NewRouter(&mockApplication{}, newTestApp())
	noop := func(ctx *Context) error { return nil }
	router.Get("/posts/{post}/comments/{comment}", noop).Name("comments.show")
	router.Get("/archive/{year}/{month?}", noop).Name("archive")
	router.Get("/", noop).Name("home")

	url, err := router.URLFor("comments.show", map[string]any{"post": "hello", "comment": 3})
	require.NoError(t, err)
	assert.Equal(t, "/posts/hello/comments/3", url)

	_, err = router.URLFor("comments.shwo")
	assert.EqualError(t, err, `route "comments.shwo" is not defined`)

	_, err = router.URLFor("comments.show", map[string]any{"post": "hello"})
	assert.EqualError(t, err, `route "comments.show" needs "comment"`)

	_, err = router.URLFor("comments.show")
	assert.EqualError(t, err, `route "comments.show" needs "post", "comment"`)

	url, err = router.URLFor("archive", map[string]any{"year": 2026})
	require.NoError(t, err)
	assert.Equal(t, "/archive/2026", url, "an optional parameter nobody filled is dropped")

	url, err = router.URLFor("archive", map[string]any{"year": 2026, "month": 12})
	require.NoError(t, err)
	assert.Equal(t, "/archive/2026/12", url)

	url, err = router.URLFor("home")
	require.NoError(t, err)
	assert.Equal(t, "/", url)
}

func TestRouteHasParam(t *testing.T) {
	router := NewRouter(&mockApplication{}, newTestApp())
	route := router.Get("/posts/{post}/comments/{comment?}", func(*Context) error { return nil })
	assert.True(t, route.HasParam("post"))
	assert.True(t, route.HasParam("comment"))
	assert.False(t, route.HasParam("pos"))
	assert.False(t, route.HasParam("comments"))

	assert.True(t, router.Get("/range/:from-:to", func(*Context) error { return nil }).HasParam("to"))
}

// URLFor fills every parameter in a segment, as URL always has, and
// leaves a constraint out of the link.
// A backslash makes a colon part of the path, not a parameter.
func TestURLForKeepsEscapedCharacters(t *testing.T) {
	router := NewRouter(&mockApplication{}, newTestApp())
	h := func(*Context) error { return nil }
	router.Get(`/clock\:now`, h).Name("clock")
	router.Get(`/at/:time\:utc`, h).Name("at")

	got, err := router.URLFor("clock")
	require.NoError(t, err)
	assert.Equal(t, "/clock:now", got)

	got, err = router.URLFor("at", map[string]any{"time": "noon"})
	require.NoError(t, err)
	assert.Equal(t, "/at/noon:utc", got)
}

func TestURLForFillsEveryParameterInASegment(t *testing.T) {
	router := NewRouter(&mockApplication{}, newTestApp())
	h := func(*Context) error { return nil }
	router.Get("/range/:from-:to", h).Name("range")
	router.Get("/files/:name.:ext", h).Name("file")
	router.Get("/users/:id<int>", h).Name("user")
	router.Get("/archive/:year/:month?", h).Name("archive")

	for name, want := range map[string]string{
		"range":   "/range/1-9",
		"file":    "/files/report.pdf",
		"user":    "/users/5",
		"archive": "/archive/2026",
	} {
		got, err := router.URLFor(name, map[string]any{"from": 1, "to": 9, "name": "report", "ext": "pdf", "id": 5, "year": 2026})
		require.NoError(t, err, name)
		assert.Equal(t, want, got, name)
	}

	_, err := router.URLFor("range", map[string]any{"from": 1})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `route "range" needs "to"`)
}
