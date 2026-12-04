package genesys

import (
	"slices"

	"github.com/genesysflow/go-genesys/container"
	"github.com/genesysflow/go-genesys/http"
	"github.com/genesysflow/go-genesys/internal/registration"
	"github.com/genesysflow/go-genesys/view"
)

// Routing declares where an application's routes come from, the way
// Laravel's withRouting(web:, api:, health:) does:
//
//	WithRouting(func(routing *genesys.Routing) {
//	    routing.Web(routes.Web).
//	        API(routes.API).
//	        Health("/up")
//	})
//
// Web routes run the "web" middleware group. API routes run the "api"
// group and are mounted under /api, so a route declared as "/posts" in
// routes/api.go answers at /api/posts.
type Routing struct {
	web       []func(*http.Router)
	api       []func(*http.Router)
	then      []func(*http.Router)
	apiPrefix string
	health    string
}

func newRouting() *Routing {
	return &Routing{apiPrefix: "/api"}
}

// Web adds route definitions to the "web" group: the browser-facing
// pages, with sessions and CSRF protection.
func (r *Routing) Web(routes ...func(*http.Router)) *Routing {
	r.web = append(r.web, routes...)
	return r
}

// API adds route definitions to the "api" group, mounted under the API
// prefix (/api unless APIPrefix changes it).
func (r *Routing) API(routes ...func(*http.Router)) *Routing {
	r.api = append(r.api, routes...)
	return r
}

// APIPrefix changes where API routes are mounted. An empty prefix mounts
// them at the root.
func (r *Routing) APIPrefix(prefix string) *Routing {
	r.apiPrefix = prefix
	return r
}

// Health answers GET path with 200 {"status":"ok"} - Laravel's /up - for
// load balancers and uptime checks. It runs no group middleware.
func (r *Routing) Health(path string) *Routing {
	r.health = path
	return r
}

// Then registers routes outside both groups, after them: a fallback, a
// development tool, anything that wants the bare router. Its routes run
// only the global middleware - not the web group's CSRF check, nor the
// api group's CORS - so a route that accepts a browser's form belongs in
// Web instead.
func (r *Routing) Then(routes ...func(*http.Router)) *Routing {
	r.then = append(r.then, routes...)
	return r
}

// register assembles the route callback `serve` and the test helpers run
// against a kernel's router.
func (r *Routing) register(middleware *Middleware) func(*http.Router) {
	web, api, then := slices.Clone(r.web), slices.Clone(r.api), slices.Clone(r.then)
	apiPrefix, health := r.apiPrefix, r.health
	webStack, apiStack := middleware.webStack(), middleware.apiStack()
	preflights := middleware.answersPreflights()

	checks := middleware.checks

	return func(router *http.Router) {
		// Checked with the routes' own, once the application has booted.
		for _, check := range checks {
			registration.Defer(check)
		}

		if health != "" {
			router.Health(health)
		}

		if len(web) > 0 {
			router.Middleware(webStack...).Group(func(group *http.Router) {
				for _, routes := range web {
					routes(group)
				}
			})
		}

		var apiRoutes []*http.Route
		if len(api) > 0 {
			router.Prefix(apiPrefix).Middleware(apiStack...).Group(func(group *http.Router) {
				for _, routes := range api {
					routes(group)
				}
				apiRoutes = group.Routes()
			})
		}

		// A browser asks before a cross-origin PUT or a request with an
		// Authorization header, with an OPTIONS request no route declares.
		// Group middleware only runs once a route matches, so without a
		// route for it the preflight is answered 405 and the CORS policy
		// never sees it. Each API path gets one, with or without a prefix.
		// The CORS policy answers a real preflight; any other OPTIONS
		// request passes on to the routes after it - one Then declares
		// for the path, or a fallback - as though this one were not there.
		if preflights && len(apiRoutes) > 0 {
			router.Middleware(apiStack...).Group(func(group *http.Router) {
				for _, path := range preflightPaths(apiRoutes, router.Routes()) {
					group.Options(path, func(ctx *http.Context) error { return ctx.FiberCtx().Next() })
				}
			})
		}

		for _, routes := range then {
			routes(router)
		}

		// Every route now exists, so a template linking to one that does
		// not is a mistake that can be reported before anyone follows
		// the link.
		if err := checkViewRoutes(router); err != nil {
			panic(err)
		}
	}
}

// preflightPaths lists, once each and in order, the paths among the API
// routes that no route on the router answers OPTIONS for.
func preflightPaths(routes, all []*http.Route) []string {
	answered := map[string]bool{}
	for _, route := range all {
		if route.GetMethod() == "OPTIONS" {
			answered[route.GetPath()] = true
		}
	}
	var paths []string
	for _, route := range routes {
		if path := route.GetPath(); !answered[path] {
			answered[path] = true
			paths = append(paths, path)
		}
	}
	return paths
}

// checkViewRoutes checks the literal route names the views use against
// the routes just registered.
func checkViewRoutes(router *http.Router) error {
	app := router.App()
	if app == nil {
		return nil
	}
	views, err := container.Resolve[*view.Manager](app)
	if err != nil || views == nil {
		return nil
	}
	return views.CheckRoutes(func(name string) bool {
		return router.NamedRoute(name) != nil
	})
}
