package auth

import (
	"fmt"
	"reflect"
	"runtime"
	"strings"
	"sync/atomic"
	"unicode"

	"github.com/genesysflow/go-genesys/container"
	"github.com/genesysflow/go-genesys/contracts"
	"github.com/genesysflow/go-genesys/errors"
	"github.com/genesysflow/go-genesys/http"
	"github.com/genesysflow/go-genesys/internal/registration"
)

// Typed, self-resolving authentication and authorization.
//
// The middleware here finds the guard and the gate in the application
// serving the request, so a route file needs neither threaded through
// to it, and nothing has to exist yet when the routes are declared:
//
//	r.Middleware(auth.Authenticated(auth.Options{RedirectTo: "/login"})).Group(func(r *http.Router) {
//	    r.Put("/posts/{post}", posts.Update, auth.Authorize((*policies.PostPolicy).Update, "post"))
//	})
//
// Abilities are named by the policy method itself rather than by a
// string, so a misspelt ability, or a policy method used against the
// wrong model, does not compile.

// The guards the AuthServiceProvider registers, by name - for
// Options.Guard and the guard arguments:
//
//	auth.Authenticated(auth.Options{Guard: auth.GuardSanctum})
const (
	// GuardWeb is the session guard: a browser signed in with a cookie.
	GuardWeb = "web"

	// GuardAPI is the token guard over the user provider's own API token
	// (auth.TokenUserProvider) - an api_token column, not personal access
	// tokens.
	GuardAPI = "api"

	// GuardSanctum is the personal access token guard: the bearer tokens
	// the *auth.TokenRepository issues (Create), stored in
	// personal_access_tokens with their abilities. Registered when the
	// application has a database.
	GuardSanctum = "sanctum"
)

// Options configures the self-resolving authentication middleware.
type Options struct {
	// Guard names the guard to authenticate with; the manager's default
	// guard when empty.
	Guard string

	// RedirectTo sends a browser that is not signed in here instead of
	// answering 401.
	RedirectTo string
}

// Authenticated rejects a request without an authenticated user - 401 for
// an API client, or a redirect to Options.RedirectTo for a browser -
// Laravel's `auth` middleware.
func Authenticated(options ...Options) http.MiddlewareFunc {
	opts := firstOptions(options)
	guards := &resolved[http.MiddlewareFunc]{}
	checkGuard("auth.Authenticated", opts.Guard)

	return func(ctx *http.Context, next func() error) error {
		guarded, err := guards.get(ctx.App(), func(app contracts.Application) (http.MiddlewareFunc, error) {
			guard, err := guardFor(app, opts.Guard)
			if err != nil {
				return nil, err
			}
			return Middleware(guard, MiddlewareOptions{RedirectTo: opts.RedirectTo}), nil
		})
		if err != nil {
			return err
		}
		return guarded(ctx, next)
	}
}

// Guest sends a signed-in user away from pages meant for visitors - the
// login and registration forms - Laravel's `guest` middleware.
func Guest(redirectTo string, guard ...string) http.MiddlewareFunc {
	name := firstString(guard)
	guards := &resolved[http.MiddlewareFunc]{}
	checkGuard("auth.Guest", name)

	return func(ctx *http.Context, next func() error) error {
		guest, err := guards.get(ctx.App(), func(app contracts.Application) (http.MiddlewareFunc, error) {
			resolvedGuard, err := guardFor(app, name)
			if err != nil {
				return nil, err
			}
			return GuestMiddleware(resolvedGuard, redirectTo), nil
		})
		if err != nil {
			return err
		}
		return guest(ctx, next)
	}
}

// ResolveUsers puts the signed-in user, if there is one, on every request
// it runs for, so a public page can tell a reader from a guest. It is
// ResolveUser with the guard looked up for you, which lets it sit in the
// global middleware stack, declared before any guard exists.
func ResolveUsers(guard ...string) http.MiddlewareFunc {
	name := firstString(guard)
	resolvers := &resolved[http.MiddlewareFunc]{}
	checkGuard("auth.ResolveUsers", name)

	return func(ctx *http.Context, next func() error) error {
		resolve, err := resolvers.get(ctx.App(), func(app contracts.Application) (http.MiddlewareFunc, error) {
			resolvedGuard, err := guardFor(app, name)
			if err != nil {
				return nil, err
			}
			return ResolveUser(resolvedGuard), nil
		})
		if err != nil {
			return err
		}
		return resolve(ctx, next)
	}
}

// ShareGate binds the application's gate to every request it runs for,
// so handlers and views can ask ctx.Can(...). It is GateMiddleware with
// the gate looked up for you.
func ShareGate() http.MiddlewareFunc {
	gates := &resolved[http.MiddlewareFunc]{}

	return func(ctx *http.Context, next func() error) error {
		share, err := gates.get(ctx.App(), func(app contracts.Application) (http.MiddlewareFunc, error) {
			gate, err := gateFor(app)
			if err != nil {
				return nil, err
			}
			return GateMiddleware(gate), nil
		})
		if err != nil {
			return err
		}
		return share(ctx, next)
	}
}

// Authorize guards a route with a policy ability on the model the route
// binds - Laravel's `can:update,post` - naming the ability by its policy
// method:
//
//	r.Put("/posts/{post}", posts.Update, auth.Authorize((*policies.PostPolicy).Update, "post"))
//
// The model is loaded from the route parameter, by its primary key or by
// column when one is given ("slug"): a missing model is a 404, and a
// denied ability a 403. The gate's Before hooks still apply.
//
// The policy has to be the one registered for the model. One that is not
// - or an ability that is not a policy method - is reported as an error
// rather than answered with a 403 that looks like an ordinary refusal.
func Authorize[P any, M any](ability func(P, Authenticatable, *M) bool, param string, column ...string) http.MiddlewareFunc {
	name := mustAbility[P](ability)
	by := firstString(column)
	gates := &resolved[*Gate]{}
	registration.Defer(func(app contracts.Application) error {
		if _, err := policyGate[P, M](app, name); err != nil {
			return fmt.Errorf("auth.Authorize: %w", err)
		}
		return nil
	})

	return func(ctx *http.Context, next func() error) error {
		gate, err := gates.get(ctx.App(), func(app contracts.Application) (*Gate, error) {
			return policyGate[P, M](app, name)
		})
		if err != nil {
			return err
		}

		if ctx.Param(param) == "" {
			// A route without the parameter would answer every request
			// 404, which reads as "no such post" rather than "this guard
			// is on the wrong route".
			if route := ctx.Route(); route != nil && !route.HasParam(param) {
				return fmt.Errorf("auth.Authorize: %s %s has no {%s} parameter to bind the model from",
					route.GetMethod(), route.GetPath(), param)
			}
		}

		var model *M
		if by != "" {
			model, err = http.BindModelBy[M](ctx, param, by)
		} else {
			model, err = http.BindModel[M](ctx, param)
		}
		if err != nil {
			return err
		}

		if !allowsForType(gate, UserFrom(ctx), name, modelType[M](), model) {
			return errors.Forbidden("This action is unauthorized.")
		}
		// The handler takes it from here rather than load it again.
		ctx.Set(authorizedKey[M](param), model)
		return next()
	}
}

// authorizedKey is where Authorize leaves the model it loaded for param.
func authorizedKey[M any](param string) string {
	return "auth.authorized:" + modelTypeName[M]() + ":" + param
}

// AuthorizedModel returns the model auth.Authorize loaded from the route
// parameter to check the policy, so the handler does not query for it a
// second time:
//
//	r.Put("/posts/{post}", posts.Update, auth.Authorize((*policies.PostPolicy).Update, "post"))
//
//	func Update(ctx *http.Context) error {
//	    post, err := auth.AuthorizedModel[models.Post](ctx, "post")
//	    ...
//	}
//
// On a route Authorize did not guard it loads the model as Authorize
// would - by primary key, or by column when one is given - a missing
// one being a 404.
func AuthorizedModel[M any](ctx *http.Context, param string, column ...string) (*M, error) {
	if model, ok := ctx.Get(authorizedKey[M](param)).(*M); ok && model != nil {
		return model, nil
	}
	if by := firstString(column); by != "" {
		return http.BindModelBy[M](ctx, param, by)
	}
	return http.BindModel[M](ctx, param)
}

// AuthorizeAny guards a route with an ability that has no model instance
// to act on - "create", "view-any" - named by its policy method:
//
//	r.Post("/posts", posts.Store, auth.AuthorizeAny((*policies.PostPolicy).Create))
func AuthorizeAny[P any](ability func(P, Authenticatable) bool) http.MiddlewareFunc {
	name := mustAbility[P](ability)
	gates := &resolved[*Gate]{}
	models := &resolved[reflect.Type]{}
	registration.Defer(func(app contracts.Application) error {
		gate, err := gateFor(app)
		if err == nil {
			_, err = modelForPolicy[P](gate, name)
		}
		if err != nil {
			return fmt.Errorf("auth.AuthorizeAny: %w", err)
		}
		return nil
	})

	return func(ctx *http.Context, next func() error) error {
		gate, err := gates.get(ctx.App(), gateFor)
		if err != nil {
			return err
		}
		model, err := models.get(ctx.App(), func(contracts.Application) (reflect.Type, error) {
			return modelForPolicy[P](gate, name)
		})
		if err != nil {
			return err
		}

		if !allowsForType(gate, UserFrom(ctx), name, model) {
			return errors.Forbidden("This action is unauthorized.")
		}
		return next()
	}
}

// Allows reports whether the request's user may perform the policy
// ability on the model - a typed ctx.Can("update", post):
//
//	if auth.Allows(ctx, (*policies.PostPolicy).Update, post) { ... }
//
// A policy that is not registered for the model panics: that is a wiring
// mistake, not a refusal.
func Allows[P any, M any](ctx *http.Context, ability func(P, Authenticatable, *M) bool, model *M) bool {
	name := mustAbility[P](ability)
	gate, err := policyGate[P, M](ctx.App(), name)
	if err != nil {
		panic(err)
	}
	return allowsForType(gate, UserFrom(ctx), name, modelType[M](), model)
}

// Ensure returns a 403 error unless the request's user may perform the
// policy ability on the model - a typed ctx.Authorize("view", post):
//
//	if err := auth.Ensure(ctx, (*policies.PostPolicy).View, post); err != nil {
//	    return err
//	}
func Ensure[P any, M any](ctx *http.Context, ability func(P, Authenticatable, *M) bool, model *M) error {
	name := mustAbility[P](ability)
	gate, err := policyGate[P, M](ctx.App(), name)
	if err != nil {
		return err
	}
	if !allowsForType(gate, UserFrom(ctx), name, modelType[M](), model) {
		return errors.Forbidden("This action is unauthorized.")
	}
	return nil
}

// AllowsAny reports whether the request's user may perform an
// instance-less policy ability - a typed ctx.Can("create", &Post{}).
func AllowsAny[P any](ctx *http.Context, ability func(P, Authenticatable) bool) bool {
	name := mustAbility[P](ability)
	gate, err := gateFor(ctx.App())
	if err != nil {
		panic(err)
	}
	model, err := modelForPolicy[P](gate, name)
	if err != nil {
		panic(err)
	}
	return allowsForType(gate, UserFrom(ctx), name, model)
}

// mustAbility derives the ability a policy method answers - Update
// answers "update", ViewAny "view-any" - and panics, at the point the
// route or check is declared, when fn is not a method of P: a closure
// has no name to derive one from.
func mustAbility[P any](fn any) string {
	name, err := abilityOf[P](fn)
	if err != nil {
		panic(err)
	}
	return name
}

func abilityOf[P any](fn any) (string, error) {
	policyType := reflect.TypeOf((*P)(nil)).Elem()

	value := reflect.ValueOf(fn)
	if value.Kind() != reflect.Func || value.IsNil() {
		return "", fmt.Errorf("auth: an ability must be a %s method, as in (%s).Update", policyType, policyType)
	}

	full := ""
	if f := runtime.FuncForPC(value.Pointer()); f != nil {
		full = f.Name()
	}
	method := full[strings.LastIndex(full, ".")+1:]
	method = strings.TrimSuffix(method, "-fm")

	if method == "" || !unicode.IsUpper(rune(method[0])) {
		return "", fmt.Errorf("auth: %s is not a %s method: name an ability as (%s).Update, not with a closure", full, policyType, policyType)
	}
	if _, ok := policyType.MethodByName(method); !ok {
		return "", fmt.Errorf("auth: %s has no method %s", policyType, method)
	}
	return abilityName(method), nil
}

// policyGate returns the application's gate, after checking that the
// policy registered for M is a P that answers the ability.
func policyGate[P any, M any](app contracts.Application, ability string) (*Gate, error) {
	gate, err := gateFor(app)
	if err != nil {
		return nil, err
	}

	model := modelType[M]()
	registered := gate.policyForType(model)
	want := reflect.TypeOf((*P)(nil)).Elem()
	switch {
	case registered == nil:
		return nil, fmt.Errorf("auth: no policy is registered for %s; register a %s with auth.RegisterPolicy[%s]", model, want, model)
	case registered.valueType != want:
		return nil, fmt.Errorf("auth: the policy registered for %s is %s, not %s", model, registered.valueType, want)
	}
	if _, ok := registered.abilities[ability]; !ok {
		return nil, fmt.Errorf("auth: %s does not answer %q: a policy method must be func(auth.Authenticatable[, *%s]) bool", want, ability, model.Name())
	}
	return gate, nil
}

// modelForPolicy finds the model a policy of type P is registered for.
func modelForPolicy[P any](gate *Gate, ability string) (reflect.Type, error) {
	want := reflect.TypeOf((*P)(nil)).Elem()

	gate.mu.RLock()
	defer gate.mu.RUnlock()
	var found reflect.Type
	for model, registered := range gate.policies {
		if registered.valueType != want {
			continue
		}
		if found != nil {
			// Which model - and which policy instance - would answer
			// would depend on map order.
			first, second := found.String(), model.String()
			if second < first {
				first, second = second, first
			}
			return nil, fmt.Errorf("auth: %s is registered as the policy of both %s and %s; "+
				"give each model a policy type of its own, or name the model with auth.AllowsFor", want, first, second)
		}
		if _, ok := registered.abilities[ability]; !ok {
			return nil, fmt.Errorf("auth: %s does not answer %q", want, ability)
		}
		found = model
	}
	if found == nil {
		return nil, fmt.Errorf("auth: %s is not registered as the policy of any model; register it with auth.RegisterPolicy", want)
	}
	return found, nil
}

// allowsForType is AllowsFor with the model type known only at run time.
//
// The policy answers, not whatever else the gate knows by that name: an
// ability defined with Gate.Define under the same name is not consulted,
// because the caller named this policy's method. Before hooks still run
// first, as they do for every check.
func allowsForType(gate *Gate, user Authenticatable, ability string, model reflect.Type, instance ...any) bool {
	if allowed, decided := gate.runBefore(user, ability, instance...); decided {
		return allowed
	}
	resolvedPolicy := gate.policyForType(model)
	if resolvedPolicy == nil {
		return false
	}
	var target any
	if len(instance) > 0 {
		target = instance[0]
	}
	allowed, _ := callPolicy(resolvedPolicy, user, ability, target)
	return allowed
}

// checkGuard has the guard a middleware names checked against the
// application once the route files have registered - when they register
// through the route provider, as serve, route:list and the test helpers
// all do - so a guard no provider registered stops the boot rather than
// answering every request that reaches it with a 500. Built anywhere
// else, the middleware finds out on its first request, as before.
func checkGuard(middleware, name string) {
	registration.Defer(func(app contracts.Application) error {
		if _, err := guardFor(app, name); err != nil {
			return fmt.Errorf("%s: %w", middleware, err)
		}
		return nil
	})
}

// guardFor resolves a guard from the application's auth manager.
func guardFor(app contracts.Application, name string) (Guard, error) {
	manager, err := container.Resolve[*Manager](app)
	if err != nil {
		return nil, fmt.Errorf("auth: no auth manager - configure the application with WithAuth, or register the AuthServiceProvider: %w", err)
	}
	if name == "" {
		return manager.Guard()
	}
	return manager.Guard(name)
}

// gateFor resolves the application's gate.
func gateFor(app contracts.Application) (*Gate, error) {
	gate, err := container.Resolve[*Gate](app)
	if err != nil {
		return nil, fmt.Errorf("auth: no gate - register the AuthServiceProvider: %w", err)
	}
	return gate, nil
}

// resolved caches a value resolved from the application serving the
// request. It is held per middleware instance, never per package: a test
// process boots many applications, and each must see its own guard.
type resolved[T any] struct {
	entry atomic.Pointer[resolvedEntry[T]]
}

type resolvedEntry[T any] struct {
	app   contracts.Application
	value T
}

func (r *resolved[T]) get(app contracts.Application, resolve func(contracts.Application) (T, error)) (T, error) {
	if entry := r.entry.Load(); entry != nil && entry.app == app {
		return entry.value, nil
	}
	value, err := resolve(app)
	if err != nil {
		var zero T
		return zero, err
	}
	r.entry.Store(&resolvedEntry[T]{app: app, value: value})
	return value, nil
}

func firstOptions(options []Options) Options {
	if len(options) > 0 {
		return options[0]
	}
	return Options{}
}

func firstString(values []string) string {
	if len(values) > 0 {
		return values[0]
	}
	return ""
}
