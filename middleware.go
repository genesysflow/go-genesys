package genesys

import (
	"crypto/sha256"
	"path/filepath"
	"slices"
	"sync"

	"github.com/genesysflow/go-genesys/env"
	"github.com/genesysflow/go-genesys/foundation"
	"github.com/genesysflow/go-genesys/http"
	"github.com/genesysflow/go-genesys/http/middleware"
	"github.com/genesysflow/go-genesys/internal/registration"
	"github.com/gofiber/fiber/v3"
)

// Middleware shapes the application's middleware, the way Laravel's
// withMiddleware(function (Middleware $middleware) { ... }) does:
//
//	WithMiddleware(func(middleware *genesys.Middleware) {
//	    middleware.Append(httpmw.Secure())
//	    middleware.Web(auth.ResolveUser(...))
//	    middleware.ValidateCSRFTokens()
//	})
//
// It starts from sensible defaults: every request gets a request ID, is
// logged, recovers from panics and honours maintenance mode, and the api
// group answers cross-origin requests.
type Middleware struct {
	app        *foundation.Application
	global     []http.MiddlewareFunc
	web        []http.MiddlewareFunc
	api        []http.MiddlewareFunc
	cors       http.MiddlewareFunc // first in the api group; nil when off
	preRouting []fiber.Handler

	// checks are what the middleware named that the booted application
	// has to confirm - a guard - run when the routes register.
	checks []registration.Check
}

func newMiddleware(app *foundation.Application) *Middleware {
	logger := app.GetLogger()
	return &Middleware{
		app: app,
		global: []http.MiddlewareFunc{
			middleware.RequestID(),
			middleware.Logger(logger),
			middleware.Recover(logger),
			middleware.Maintenance(middleware.MaintenanceConfig{
				Path: filepath.Join(app.BasePath(), middleware.DefaultDownFilePath),
			}),
		},
		// An API is meant to be called from elsewhere; the session-backed
		// site is not, and advertising its pages as cross-origin readable
		// would give away what its cookie protects.
		cors: middleware.CORS(),
	}
}

// App is the application being configured, for middleware that needs
// its configuration or logger.
func (m *Middleware) App() *foundation.Application {
	return m.app
}

// Append adds middleware to the end of the global stack, which every
// route runs.
func (m *Middleware) Append(middleware ...http.MiddlewareFunc) *Middleware {
	m.global = append(m.global, middleware...)
	return m
}

// Prepend adds middleware to the front of the global stack.
func (m *Middleware) Prepend(middleware ...http.MiddlewareFunc) *Middleware {
	m.global = append(slices.Clone(middleware), m.global...)
	return m
}

// Use replaces the global stack, defaults and all.
func (m *Middleware) Use(middleware ...http.MiddlewareFunc) *Middleware {
	m.global = slices.Clone(middleware)
	return m
}

// Web appends middleware to the "web" group, which every route declared
// with Routing.Web runs.
func (m *Middleware) Web(middleware ...http.MiddlewareFunc) *Middleware {
	m.web = append(m.web, middleware...)
	return m
}

// API appends middleware to the "api" group, which every route declared
// with Routing.API runs.
func (m *Middleware) API(middleware ...http.MiddlewareFunc) *Middleware {
	m.api = append(m.api, middleware...)
	return m
}

// CORS replaces the api group's cross-origin policy, which by default
// lets any origin read the API without credentials:
//
//	middleware.CORS(httpmw.CORSConfig{
//	    AllowOrigins:     "https://app.example.com",
//	    AllowMethods:     "GET,POST,PUT,PATCH,DELETE,OPTIONS",
//	    AllowHeaders:     "Origin,Content-Type,Accept,Authorization",
//	    AllowCredentials: true,
//	})
//
// It replaces the default rather than running after it, so an origin the
// new policy refuses gets no Access-Control-Allow-Origin at all.
func (m *Middleware) CORS(config middleware.CORSConfig) *Middleware {
	m.cors = middleware.CORS(config)
	return m
}

// WithoutCORS leaves the api group without a cross-origin policy, for an
// API only ever called from its own origin, or one whose policy is set
// elsewhere - a proxy, or middleware added with API.
func (m *Middleware) WithoutCORS() *Middleware {
	m.cors = nil
	return m
}

// PreRouting adds handlers that run before the router matches a request,
// for the few things that decide what the request is - see
// http.KernelConfig.PreRouting. MethodOverride, which lets an HTML form
// reach a PUT or DELETE route, is the case this exists for:
//
//	middleware.PreRouting(httpmw.MethodOverride())
func (m *Middleware) PreRouting(handlers ...fiber.Handler) *Middleware {
	m.preRouting = append(m.preRouting, handlers...)
	return m
}

// ValidateCSRFTokens protects the web group's forms against cross-site
// request forgery, signing tokens with a key derived from APP_KEY so every
// instance of the application accepts every other's. except lists path
// prefixes to leave unchecked.
//
// Without an APP_KEY there is nothing safe to sign with, so protection
// stays off and a warning is logged, once, when the site first serves a
// request: run `key:generate`. It is not logged when the application is
// merely created, so a console command - key:generate itself among them -
// does not print it.
func (m *Middleware) ValidateCSRFTokens(except ...string) *Middleware {
	secret := csrfSecret(m.app)
	if secret == nil {
		app := m.app
		var warned sync.Once
		return m.Web(func(ctx *http.Context, next func() error) error {
			warned.Do(func() {
				app.GetLogger().Warn("CSRF protection is off: set APP_KEY to enable it")
			})
			return next()
		})
	}

	return m.Web(middleware.CSRF(middleware.CSRFConfig{
		Secret:         secret,
		CookieInsecure: !m.app.IsProduction(),
		Except:         except,
	}))
}

// csrfSecret derives the CSRF signing key from the application key, or
// returns nil when there is none.
func csrfSecret(app *foundation.Application) []byte {
	key := app.GetConfig().GetString("app.key")
	if key == "" {
		key = env.Get("APP_KEY", "")
	}
	if key == "" {
		return nil
	}

	sum := sha256.Sum256([]byte(key))
	return sum[:]
}

// globalStack is never nil, even when Use emptied it: an empty stack is
// bound as one, rather than read by `serve` as "none configured" and
// replaced with its own defaults.
func (m *Middleware) globalStack() []http.MiddlewareFunc {
	return append(make([]http.MiddlewareFunc, 0, len(m.global)), m.global...)
}
func (m *Middleware) webStack() []http.MiddlewareFunc { return slices.Clone(m.web) }
func (m *Middleware) apiStack() []http.MiddlewareFunc {
	if m.cors == nil {
		return slices.Clone(m.api)
	}
	return append([]http.MiddlewareFunc{m.cors}, m.api...)
}

// answersPreflights reports whether the api group has a CORS policy to
// answer a browser's preflight with.
func (m *Middleware) answersPreflights() bool { return m.cors != nil }
