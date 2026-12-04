package http_test

import (
	"errors"
	"testing"

	"github.com/genesysflow/go-genesys/container"
	"github.com/genesysflow/go-genesys/contracts"
	"github.com/genesysflow/go-genesys/foundation"
	genhttp "github.com/genesysflow/go-genesys/http"
	"github.com/genesysflow/go-genesys/http/middleware"
	"github.com/genesysflow/go-genesys/session"
	"github.com/gofiber/fiber/v3"
	"github.com/valyala/fasthttp"
)

// These benchmarks drive the Fiber handler directly with a reused
// fasthttp.RequestCtx, so they measure the framework's per-request cost
// and nothing of the network stack. BenchmarkRawFiber is the floor:
// the gap between it and the others is what Genesys adds.

func benchKernel(b *testing.B) *genhttp.Kernel {
	b.Helper()
	b.Setenv("APP_DEBUG", "false")
	app := foundation.New()
	if err := app.Boot(); err != nil {
		b.Fatal(err)
	}
	return genhttp.NewKernel(app, genhttp.KernelConfig{DisableStartupMessage: true})
}

func serve(b *testing.B, handler fasthttp.RequestHandler, method, uri string, headers ...string) {
	b.Helper()
	var fctx fasthttp.RequestCtx
	fctx.Request.Header.SetMethod(method)
	fctx.Request.SetRequestURI(uri)
	for i := 0; i+1 < len(headers); i += 2 {
		fctx.Request.Header.Set(headers[i], headers[i+1])
	}

	// Prime once, so one-off lazy initialisation stays out of the loop
	// and a broken route fails the benchmark instead of measuring a 404.
	handler(&fctx)
	fctx.ResetUserValues()
	if status := fctx.Response.StatusCode(); status >= 400 {
		b.Fatalf("%s %s: status %d: %s", method, uri, status, fctx.Response.Body())
	}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		// A server starts every request with fresh user values; Fiber
		// keeps request locals there (the session ID among them), so
		// leaving them would carry one request's state into the next.
		fctx.Response.Reset()
		fctx.ResetUserValues()
		handler(&fctx)
	}
}

func BenchmarkRawFiber(b *testing.B) {
	app := fiber.New()
	app.Get("/ping", func(c fiber.Ctx) error { return c.SendString("pong") })
	serve(b, app.Handler(), "GET", "/ping")
}

func BenchmarkKernelString(b *testing.B) {
	k := benchKernel(b)
	k.GET("/ping", func(ctx *genhttp.Context) error { return ctx.String("pong") })
	serve(b, k.Fiber().Handler(), "GET", "/ping")
}

func BenchmarkKernelParamJSON(b *testing.B) {
	k := benchKernel(b)
	k.GET("/users/:id", func(ctx *genhttp.Context) error {
		return ctx.JSONResponse(map[string]any{"id": ctx.ParamInt("id"), "q": ctx.Query("q")})
	})
	serve(b, k.Fiber().Handler(), "GET", "/users/42?q=hello")
}

func BenchmarkKernelMiddlewareStack(b *testing.B) {
	k := benchKernel(b)
	k.Use(
		middleware.Recover(nil),
		middleware.RequestID(),
		middleware.Secure(),
		middleware.CORS(),
		func(ctx *genhttp.Context, next func() error) error {
			ctx.Set("user", 1)
			return next()
		},
	)
	k.GET("/ping", func(ctx *genhttp.Context) error { return ctx.String("pong") })
	serve(b, k.Fiber().Handler(), "GET", "/ping", "X-Request-ID", "fixed")
}

func BenchmarkKernelNestedGroups(b *testing.B) {
	k := benchKernel(b)
	pass := func(ctx *genhttp.Context, next func() error) error { return next() }
	k.Use(pass)
	k.Group("/api", func(api *genhttp.Router) {
		api.Group("/v1", func(v1 *genhttp.Router) {
			v1.Group("/admin", func(admin *genhttp.Router) {
				admin.GET("/ping", func(ctx *genhttp.Context) error { return ctx.String("pong") }, pass)
			}, pass)
		}, pass)
	}, pass)
	serve(b, k.Fiber().Handler(), "GET", "/api/v1/admin/ping")
}

func BenchmarkKernelError(b *testing.B) {
	k := benchKernel(b)
	k.GET("/missing", func(ctx *genhttp.Context) error {
		return fiber.NewError(fiber.StatusNotFound, "no such thing")
	})
	handler := k.Fiber().Handler()

	var fctx fasthttp.RequestCtx
	fctx.Request.Header.SetMethod("GET")
	fctx.Request.SetRequestURI("/missing")
	fctx.Request.Header.Set("Accept", "application/json")
	b.ReportAllocs()
	for b.Loop() {
		fctx.Response.Reset()
		handler(&fctx)
	}
	if fctx.Response.StatusCode() != fiber.StatusNotFound {
		b.Fatalf("status %d", fctx.Response.StatusCode())
	}
}

func BenchmarkContainerResolve(b *testing.B) {
	app := foundation.New()
	if err := app.Boot(); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := container.Resolve[contracts.Logger](app); err != nil {
			b.Fatal(err)
		}
	}
}

var errSink error

func BenchmarkContainerResolveMissing(b *testing.B) {
	app := foundation.New()
	if err := app.Boot(); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		_, errSink = container.Resolve[any](app, "error.handler")
	}
	if errSink == nil {
		b.Fatal(errors.New("expected error.handler to be unbound"))
	}
}

func benchSessionKernel(b *testing.B) *genhttp.Kernel {
	b.Helper()
	b.Setenv("APP_DEBUG", "false")
	app := foundation.New()
	app.InstanceType(session.NewManager())
	if err := app.Boot(); err != nil {
		b.Fatal(err)
	}
	return genhttp.NewKernel(app, genhttp.KernelConfig{DisableStartupMessage: true})
}

// A client that sends no cookie - an API caller, a health check, a bot -
// on a route that never touches the session.
func BenchmarkKernelSessionCookieless(b *testing.B) {
	k := benchSessionKernel(b)
	k.GET("/ping", func(ctx *genhttp.Context) error { return ctx.String("pong") })
	serve(b, k.Fiber().Handler(), "GET", "/ping")
}

// A browser returning with an established session.
func BenchmarkKernelSessionReturning(b *testing.B) {
	k := benchSessionKernel(b)
	k.GET("/login", func(ctx *genhttp.Context) error {
		_ = ctx.Session().Set("user_id", 1)
		return ctx.String("ok")
	})
	k.GET("/ping", func(ctx *genhttp.Context) error { return ctx.String("pong") })
	handler := k.Fiber().Handler()

	var login fasthttp.RequestCtx
	login.Request.Header.SetMethod("GET")
	login.Request.SetRequestURI("/login")
	handler(&login)
	cookie := string(login.Response.Header.PeekCookie("genesys_session"))
	if cookie == "" {
		b.Fatal("login set no session cookie")
	}
	var c fasthttp.Cookie
	if err := c.Parse(cookie); err != nil {
		b.Fatal(err)
	}
	serve(b, handler, "GET", "/ping", "Cookie", "genesys_session="+string(c.Value()))
}
