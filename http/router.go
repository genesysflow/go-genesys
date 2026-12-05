package http

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/genesysflow/go-genesys/contracts"
	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/static"
)

// HandlerFunc is the function signature for route handlers.
type HandlerFunc func(ctx *Context) error

// MiddlewareFunc is the function signature for middleware.
type MiddlewareFunc func(ctx *Context, next func() error) error

// Router wraps Fiber's router with Laravel-style route groups.
type Router struct {
	app         contracts.Application
	fiber       *fiber.App
	prefix      string
	namePrefix  string
	middleware  []MiddlewareFunc
	routes      []*Route
	namedRoutes map[string]*Route
	groups      []*Router
	parent      *Router
	shared      *routerShared
}

// routerShared is state common to a router and every group beneath it.
type routerShared struct {
	// generation counts changes to any middleware stack in the tree. A
	// route's assembled chain is cached against the generation it was
	// built at, so registering middleware late - Use after the routes,
	// Route.Middleware after the route - is seen by the next request
	// without every request re-assembling its chain.
	generation atomic.Uint64
}

// NewRouter creates a new Router instance.
func NewRouter(app contracts.Application, fiberApp *fiber.App) *Router {
	return &Router{
		app:         app,
		fiber:       fiberApp,
		routes:      make([]*Route, 0),
		namedRoutes: make(map[string]*Route),
		groups:      make([]*Router, 0),
		shared:      &routerShared{},
	}
}

// wrapHandler wraps a HandlerFunc to a Fiber handler.
func (r *Router) wrapHandler(handler HandlerFunc, middleware ...MiddlewareFunc) fiber.Handler {
	return r.wrapRouteHandler(nil, handler, middleware...)
}

// routerLocalKey is the Fiber locals key under which a request records the
// router that dispatched it. A *Response holds only the Fiber context, so
// this is how it reaches the route table to resolve a route name; a
// package-private key type keeps it out of the way of application locals.
type routerLocalKey struct{}

// routerFromCtx returns the router that dispatched the request, or nil for
// a request that never went through one (raw Fiber middleware, say).
func routerFromCtx(c fiber.Ctx) *Router {
	router, _ := c.Locals(routerLocalKey{}).(*Router)
	return router
}

// wrapRouteHandler wraps a HandlerFunc to a Fiber handler, recording the
// route that matched so handlers can reach it via ctx.Route(). route may
// be nil for handlers registered outside the route table (fallbacks).
func (r *Router) wrapRouteHandler(route *Route, handler HandlerFunc, middleware ...MiddlewareFunc) fiber.Handler {
	// A fallback has no Route to hold its chain, so it keeps one here.
	var fallbackChain atomic.Pointer[middlewareChain]
	middleware = slices.Clone(middleware)

	return func(c fiber.Ctx) error {
		// Recorded on the Fiber context rather than only on the Context,
		// so that anything built from the request - a Response, say - can
		// still resolve a route name.
		c.Locals(routerLocalKey{}, r)

		state := newRequestState(c, r.app)
		ctx := &state.ctx

		// Route middleware is read at request time, not registration
		// time: Route.Middleware() is chained after the route is
		// registered.
		var stack []MiddlewareFunc
		if route != nil {
			ctx.setRoute(route)
			stack = r.chain(&route.chain, route.middleware)
		} else {
			stack = r.chain(&fallbackChain, middleware)
		}

		err := state.chain.run(ctx, stack, handler)
		if ctx.background != nil {
			startBackground(ctx.app, ctx.background)
		}
		if err != nil {
			if handled, presentErr := presentValidationFailure(ctx, err); handled {
				return presentErr
			}
		}
		return err
	}
}

// middlewareChain is a route's complete middleware stack - every
// enclosing router's, outermost first, then the route's own - as of one
// generation of the router tree.
type middlewareChain struct {
	generation uint64
	stack      []MiddlewareFunc
}

// chain returns the full middleware stack for a route of this router
// whose own middleware is own, reusing the cached stack unless some
// router in the tree, or the route, has had middleware added since.
func (r *Router) chain(cache *atomic.Pointer[middlewareChain], own []MiddlewareFunc) []MiddlewareFunc {
	// Read before building: middleware registered while the stack is
	// being assembled bumps the generation past this one, so the next
	// request rebuilds rather than keeping a stack that may predate it.
	generation := r.shared.generation.Load()
	if cached := cache.Load(); cached != nil && cached.generation == generation {
		return cached.stack
	}

	var lineage []*Router
	for router := r; router != nil; router = router.parent {
		lineage = append(lineage, router)
	}

	size := len(own)
	for _, router := range lineage {
		size += len(router.middleware)
	}
	stack := make([]MiddlewareFunc, 0, size)
	for i := len(lineage) - 1; i >= 0; i-- {
		stack = append(stack, lineage[i].middleware...)
	}
	stack = append(stack, own...)

	cache.Store(&middlewareChain{generation: generation, stack: stack})
	return stack
}

// middlewareChanged invalidates every cached chain in the router tree.
func (r *Router) middlewareChanged() {
	r.shared.generation.Add(1)
}

// App returns the application instance.
func (r *Router) App() contracts.Application {
	return r.app
}

// GET registers a GET route.
func (r *Router) GET(path string, handler HandlerFunc, middleware ...MiddlewareFunc) *Route {
	return r.addRoute("GET", path, handler, middleware...)
}

// POST registers a POST route.
func (r *Router) POST(path string, handler HandlerFunc, middleware ...MiddlewareFunc) *Route {
	return r.addRoute("POST", path, handler, middleware...)
}

// PUT registers a PUT route.
func (r *Router) PUT(path string, handler HandlerFunc, middleware ...MiddlewareFunc) *Route {
	return r.addRoute("PUT", path, handler, middleware...)
}

// PATCH registers a PATCH route.
func (r *Router) PATCH(path string, handler HandlerFunc, middleware ...MiddlewareFunc) *Route {
	return r.addRoute("PATCH", path, handler, middleware...)
}

// DELETE registers a DELETE route.
func (r *Router) DELETE(path string, handler HandlerFunc, middleware ...MiddlewareFunc) *Route {
	return r.addRoute("DELETE", path, handler, middleware...)
}

// OPTIONS registers an OPTIONS route.
func (r *Router) OPTIONS(path string, handler HandlerFunc, middleware ...MiddlewareFunc) *Route {
	return r.addRoute("OPTIONS", path, handler, middleware...)
}

// HEAD registers a HEAD route.
func (r *Router) HEAD(path string, handler HandlerFunc, middleware ...MiddlewareFunc) *Route {
	return r.addRoute("HEAD", path, handler, middleware...)
}

// Any registers a route for all HTTP methods.
func (r *Router) Any(path string, handler HandlerFunc, middleware ...MiddlewareFunc) *Route {
	methods := []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS", "HEAD"}
	var route *Route
	for _, method := range methods {
		route = r.addRoute(method, path, handler, middleware...)
	}
	return route
}

// Match registers a route for specific HTTP methods.
func (r *Router) Match(methods []string, path string, handler HandlerFunc, middleware ...MiddlewareFunc) *Route {
	var route *Route
	for _, method := range methods {
		route = r.addRoute(method, path, handler, middleware...)
	}
	return route
}

// addRoute adds a route to the router.
func (r *Router) addRoute(method, path string, handler HandlerFunc, middleware ...MiddlewareFunc) *Route {
	fullPath := r.prefix + normalizePath(path)

	route := &Route{
		method:  method,
		path:    fullPath,
		handler: handler,
		// Copied, so the route owns its stack: appending to a slice the
		// caller also passed to other routes would write into its spare
		// capacity, and Route.Middleware on one route would then change
		// what another one runs.
		middleware: slices.Clone(middleware),
		router:     r,
	}
	r.routes = append(r.routes, route)

	// Register with Fiber
	wrappedHandler := r.wrapRouteHandler(route, handler)
	switch method {
	case "GET":
		r.fiber.Get(fullPath, wrappedHandler)
	case "POST":
		r.fiber.Post(fullPath, wrappedHandler)
	case "PUT":
		r.fiber.Put(fullPath, wrappedHandler)
	case "PATCH":
		r.fiber.Patch(fullPath, wrappedHandler)
	case "DELETE":
		r.fiber.Delete(fullPath, wrappedHandler)
	case "OPTIONS":
		r.fiber.Options(fullPath, wrappedHandler)
	case "HEAD":
		r.fiber.Head(fullPath, wrappedHandler)
	}

	return route
}

// Group creates a route group with shared attributes.
func (r *Router) Group(prefix string, fn func(*Router), middleware ...MiddlewareFunc) {
	group := &Router{
		app:         r.app,
		fiber:       r.fiber,
		prefix:      r.prefix + normalizePath(prefix),
		namePrefix:  r.namePrefix,
		middleware:  slices.Clone(middleware), // owned, as for a route's
		routes:      make([]*Route, 0),
		namedRoutes: r.namedRoutes, // Share named routes with parent
		groups:      make([]*Router, 0),
		parent:      r,
		shared:      r.shared,
	}

	r.groups = append(r.groups, group)
	fn(group)
}

// Use registers global middleware for this router/group.
func (r *Router) Use(middleware ...MiddlewareFunc) {
	r.middleware = append(r.middleware, middleware...)
	r.middlewareChanged()
}

// Static serves static files from a directory.
func (r *Router) Static(prefix, root string) {
	fullPath := r.prefix + prefix
	r.fiber.Use(fullPath, static.New(root))
}

// Routes returns all registered routes, including routes registered on
// nested groups.
func (r *Router) Routes() []*Route {
	routes := append([]*Route(nil), r.routes...)
	for _, group := range r.groups {
		routes = append(routes, group.Routes()...)
	}
	return routes
}

// NamedRoute returns a route by name.
func (r *Router) NamedRoute(name string) *Route {
	return r.namedRoutes[name]
}

// URL generates a URL for a named route.
func (r *Router) URL(name string, params ...map[string]any) string {
	route := r.namedRoutes[name]
	if route == nil {
		return ""
	}

	path := route.path
	if len(params) > 0 {
		for key, value := range params[0] {
			// Replace route parameters like :id with actual values
			// This is a simple implementation
			path = replaceParam(path, key, value)
		}
	}
	return path
}

// replaceParam replaces a :key route parameter with the value,
// URL-escaping it. ":id" only matches the whole parameter name, so it
// never corrupts ":idx".
func replaceParam(path, key string, value any) string {
	placeholder := ":" + key
	encoded := url.PathEscape(fmt.Sprint(value))

	var sb strings.Builder
	for i := 0; i < len(path); {
		if strings.HasPrefix(path[i:], placeholder) {
			end := i + len(placeholder)
			if end == len(path) || !isParamNameChar(path[end]) {
				sb.WriteString(encoded)
				i = end
				continue
			}
		}
		sb.WriteByte(path[i])
		i++
	}
	return sb.String()
}

func isParamNameChar(c byte) bool {
	return c == '_' ||
		(c >= 'a' && c <= 'z') ||
		(c >= 'A' && c <= 'Z') ||
		(c >= '0' && c <= '9')
}

// Route represents a single route.
type Route struct {
	name       string
	method     string
	path       string
	handler    HandlerFunc
	middleware []MiddlewareFunc
	router     *Router
	chain      atomic.Pointer[middlewareChain]
}

// Name sets the route name. Inside a group started with Router.Name, the
// group's prefix is prepended: "show" under Name("posts.") is
// "posts.show".
//
// A name another route already has panics: the URL it generates would
// depend on which route was named last, and a link meant for one route
// would lead to the other - or fail for want of its parameters. Inside a
// route file the panic stops the boot, as `serve` and `route:list`
// report it. Renaming a route frees its old name.
func (r *Route) Name(name string) *Route {
	if r.router != nil {
		name = r.router.namePrefix + name
	}
	if r.router != nil {
		if existing := r.router.namedRoutes[name]; existing != nil && existing != r {
			panic(fmt.Errorf("http: route name %q is already %s %s's; %s %s cannot have it too",
				name, existing.method, existing.path, r.method, r.path))
		}
		if r.name != "" && r.router.namedRoutes[r.name] == r {
			delete(r.router.namedRoutes, r.name)
		}
		r.router.namedRoutes[name] = r
	}
	r.name = name
	return r
}

// Middleware adds middleware to the route.
func (r *Route) Middleware(middleware ...MiddlewareFunc) *Route {
	r.middleware = append(r.middleware, middleware...)
	if r.router != nil {
		r.router.middlewareChanged()
	}
	return r
}

// GetName returns the route name.
func (r *Route) GetName() string {
	return r.name
}

// GetPath returns the route path.
func (r *Route) GetPath() string {
	return r.path
}

// GetMethod returns the route method.
func (r *Route) GetMethod() string {
	return r.method
}

// GetHandler returns the route handler.
func (r *Route) GetHandler() HandlerFunc {
	return r.handler
}

// Resource creates RESTful routes for a resource, with the model's
// parameter named :id - /posts/:id. ResourceParam names it after the
// model instead, which is what BindModel and auth.Authorize read.
func (r *Router) Resource(name string, controller ResourceController) {
	r.resource(name, ":id", controller, true)
}

// APIResource creates API RESTful routes (without create/edit), with the
// model's parameter named :id. See APIResourceParam.
func (r *Router) APIResource(name string, controller APIResourceController) {
	r.resource(name, ":id", controller, false)
}

// ResourceParam creates the routes Resource does, with the model's
// parameter named param - Laravel's {project} - rather than :id, so the
// controller binds the model the way a hand-written route does:
//
//	r.ResourceParam("projects", "project", &controllers.ProjectController{})
//	// GET /projects/{project} projects.show, and the rest
//
//	project, err := http.BindModel[models.Project](ctx, "project")
//
// A param that is not a plain name - letters, digits and _ - panics, which
// fails the route file at boot.
func (r *Router) ResourceParam(name, param string, controller ResourceController) {
	r.resource(name, resourceParam(param), controller, true)
}

// APIResourceParam creates the routes APIResource does - index, store,
// show, update and destroy - with the model's parameter named param:
//
//	r.APIResourceParam("projects", "project", &controllers.ProjectController{})
func (r *Router) APIResourceParam(name, param string, controller APIResourceController) {
	r.resource(name, resourceParam(param), controller, false)
}

// resourceParam is param as a path segment, refusing anything a route
// parameter cannot be called.
func resourceParam(param string) string {
	if param == "" || strings.IndexFunc(param, func(c rune) bool { return !isParamNameChar(byte(c)) || c > 127 }) >= 0 {
		panic(fmt.Sprintf("http: resource parameter %q is not a parameter name: use letters, digits and _", param))
	}
	return "{" + param + "}"
}

// resource registers a resource's routes; pages adds the create and edit
// forms.
func (r *Router) resource(name, param string, controller APIResourceController, pages bool) {
	base := "/" + name
	member := base + "/" + param
	r.GET(base, controller.Index).Name(name + ".index")
	if pages {
		r.GET(base+"/create", controller.(ResourceController).Create).Name(name + ".create")
	}
	r.POST(base, controller.Store).Name(name + ".store")
	r.GET(member, controller.Show).Name(name + ".show")
	if pages {
		r.GET(member+"/edit", controller.(ResourceController).Edit).Name(name + ".edit")
	}
	r.PUT(member, controller.Update).Name(name + ".update")
	r.PATCH(member, controller.Update).Name(name + ".update.patch")
	r.DELETE(member, controller.Destroy).Name(name + ".destroy")
}

// ResourceController defines the interface for resourceful controllers.
type ResourceController interface {
	Index(ctx *Context) error
	Create(ctx *Context) error
	Store(ctx *Context) error
	Show(ctx *Context) error
	Edit(ctx *Context) error
	Update(ctx *Context) error
	Destroy(ctx *Context) error
}

// APIResourceController defines the interface for API resourceful controllers.
type APIResourceController interface {
	Index(ctx *Context) error
	Store(ctx *Context) error
	Show(ctx *Context) error
	Update(ctx *Context) error
	Destroy(ctx *Context) error
}
