package auth_test

import (
	"net/http/httptest"
	"testing"

	"github.com/genesysflow/go-genesys/auth"
	"github.com/genesysflow/go-genesys/database"
	"github.com/genesysflow/go-genesys/foundation"
	genhttp "github.com/genesysflow/go-genesys/http"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// typedApp is an application with a gate and an auth manager in its
// container - what the AuthServiceProvider binds - so the self-resolving
// middleware has something to find. actingAs, when positive, signs that
// user in for every request.
func typedApp(t *testing.T, actingAs *int64, register func(gate *auth.Gate)) *genhttp.Kernel {
	t.Helper()
	setupAuthApp(t) // the users table, and alice as user 1

	gate := auth.NewGate()
	if register != nil {
		register(gate)
	}
	manager := auth.NewManager()
	manager.RegisterGuard("web", &stubGuard{actingAs: actingAs})
	manager.SetDefaultGuard("web")

	app := foundation.New()
	require.NoError(t, app.InstanceType(gate))
	require.NoError(t, app.InstanceType(manager))
	require.NoError(t, app.Boot())

	kernel := genhttp.NewKernel(app, genhttp.KernelConfig{DisableStartupMessage: true})
	kernel.Use(func(ctx *genhttp.Context, next func() error) error {
		if actingAs != nil && *actingAs > 0 {
			ctx.SetUser(&User{Model: database.Model{ID: *actingAs}})
		}
		return next()
	})
	return kernel
}

// stubGuard signs in whoever actingAs names, the way a session would.
type stubGuard struct{ actingAs *int64 }

func (g *stubGuard) User(ctx *genhttp.Context) auth.Authenticatable {
	if g.actingAs == nil || *g.actingAs <= 0 {
		return nil
	}
	return &User{Model: database.Model{ID: *g.actingAs}}
}
func (g *stubGuard) Check(ctx *genhttp.Context) bool { return g.User(ctx) != nil }
func (g *stubGuard) ID(ctx *genhttp.Context) any {
	if user := g.User(ctx); user != nil {
		return user.GetAuthIdentifier()
	}
	return nil
}

func get(t *testing.T, kernel *genhttp.Kernel, path string, headers ...string) (int, string) {
	t.Helper()
	req := httptest.NewRequest("GET", path, nil)
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	resp, err := kernel.Fiber().Test(req, fiber.TestConfig{Timeout: 0})
	require.NoError(t, err)
	return resp.StatusCode, resp.Header.Get("Location")
}

func registerUserPolicy(t *testing.T) func(*auth.Gate) {
	return func(gate *auth.Gate) {
		require.NoError(t, auth.RegisterPolicy[User](gate, &UserPolicy{}))
	}
}

func TestAuthorizeNamesTheAbilityByPolicyMethod(t *testing.T) {
	actingAs := int64(1)
	kernel := typedApp(t, &actingAs, registerUserPolicy(t))

	ran := false
	kernel.Router().Get("/users/{user}/edit", func(ctx *genhttp.Context) error {
		ran = true
		return ctx.String("edit")
	}, auth.Authorize((*UserPolicy).Update, "user"))

	status, _ := get(t, kernel, "/users/1/edit")
	assert.Equal(t, 200, status)
	assert.True(t, ran)

	actingAs, ran = 2, false
	status, _ = get(t, kernel, "/users/1/edit")
	assert.Equal(t, 403, status)
	assert.False(t, ran, "the handler must not run for a denied request")

	status, _ = get(t, kernel, "/users/999/edit")
	assert.Equal(t, 404, status, "a missing model is a 404, before the policy is asked")
}

func TestAuthorizeBindsOnAColumn(t *testing.T) {
	actingAs := int64(1)
	kernel := typedApp(t, &actingAs, registerUserPolicy(t))

	kernel.Router().Get("/people/{user}", func(ctx *genhttp.Context) error {
		return ctx.String("ok")
	}, auth.Authorize((*UserPolicy).Update, "user", "email"))

	status, _ := get(t, kernel, "/people/alice@example.com")
	assert.Equal(t, 200, status)
}

func TestAuthorizeHonoursBeforeHooks(t *testing.T) {
	actingAs := int64(2) // not alice, so the policy alone would refuse
	kernel := typedApp(t, &actingAs, func(gate *auth.Gate) {
		require.NoError(t, auth.RegisterPolicy[User](gate, &UserPolicy{}))
		gate.Before(func(user auth.Authenticatable, ability string, args ...any) *bool {
			allowed := ability == "update"
			return &allowed
		})
	})

	kernel.Router().Get("/users/{user}/edit", func(ctx *genhttp.Context) error {
		return ctx.String("edit")
	}, auth.Authorize((*UserPolicy).Update, "user"))

	status, _ := get(t, kernel, "/users/1/edit")
	assert.Equal(t, 200, status, "the before hook answers for the policy, as it does for gate.Allows")
}

// A policy that is not the one registered for the model is a wiring
// mistake, and must not pass for an ordinary 403.
func TestAuthorizeReportsAPolicyThatIsNotRegistered(t *testing.T) {
	actingAs := int64(1)
	kernel := typedApp(t, &actingAs, nil)

	kernel.Router().Get("/users/{user}/edit", func(ctx *genhttp.Context) error {
		return ctx.String("edit")
	}, auth.Authorize((*UserPolicy).Update, "user"))

	status, _ := get(t, kernel, "/users/1/edit")
	assert.Equal(t, 500, status)
}

type otherUserPolicy struct{}

func (otherUserPolicy) Update(actor auth.Authenticatable, target *User) bool { return true }

func TestAuthorizeReportsTheWrongPolicy(t *testing.T) {
	actingAs := int64(2)
	kernel := typedApp(t, &actingAs, registerUserPolicy(t))

	kernel.Router().Get("/users/{user}/edit", func(ctx *genhttp.Context) error {
		return ctx.String("edit")
	}, auth.Authorize(otherUserPolicy.Update, "user"))

	status, _ := get(t, kernel, "/users/1/edit")
	assert.Equal(t, 500, status, "a policy that is not the model's is an error, not a 200 or a 403")
}

func TestAbilityNamesFromMethodExpressions(t *testing.T) {
	// A value-receiver method, referenced through the value or the
	// pointer, names the same ability.
	assert.NotPanics(t, func() { auth.Authorize(otherUserPolicy.Update, "user") })
	assert.NotPanics(t, func() { auth.Authorize((*otherUserPolicy).Update, "user") })

	// A closure has no method name to derive the ability from, and is
	// refused where the route is declared.
	defer func() {
		recovered := recover()
		require.NotNil(t, recovered, "a closure must be refused")
		assert.Contains(t, recovered.(error).Error(), "not with a closure")
	}()
	auth.Authorize(func(*UserPolicy, auth.Authenticatable, *User) bool { return true }, "user")
}

func TestAuthorizeAnyUsesTheModelThePolicyIsRegisteredFor(t *testing.T) {
	actingAs := int64(0)
	kernel := typedApp(t, &actingAs, registerUserPolicy(t))

	kernel.Router().Get("/users/new", func(ctx *genhttp.Context) error {
		return ctx.String("new")
	}, auth.AuthorizeAny((*UserPolicy).Create))

	status, _ := get(t, kernel, "/users/new")
	assert.Equal(t, 403, status, "a guest may not create")

	actingAs = 1
	status, _ = get(t, kernel, "/users/new")
	assert.Equal(t, 200, status)
}

// One policy type registered for two models leaves an instance-less check
// without a model to ask; it must say so rather than pick one by chance.
func TestAuthorizeAnyRefusesAPolicyOfTwoModels(t *testing.T) {
	actingAs := int64(1)
	kernel := typedApp(t, &actingAs, func(gate *auth.Gate) {
		require.NoError(t, auth.RegisterPolicy[User](gate, &CreatorPolicy{}))
		require.NoError(t, auth.RegisterPolicy[Post](gate, &CreatorPolicy{}))
	})

	kernel.Router().Get("/new", func(ctx *genhttp.Context) error {
		return ctx.String("new")
	}, auth.AuthorizeAny((*CreatorPolicy).Create))

	status, _ := get(t, kernel, "/new")
	assert.Equal(t, 500, status)
}

// CreatorPolicy answers only an instance-less ability, so it fits any model.
type CreatorPolicy struct{}

func (p *CreatorPolicy) Create(actor auth.Authenticatable) bool { return actor != nil }

func TestAllowsAndEnsureInAHandler(t *testing.T) {
	actingAs := int64(1)
	kernel := typedApp(t, &actingAs, registerUserPolicy(t))

	alice := &User{Model: database.Model{ID: 1}}
	kernel.Router().Get("/check", func(ctx *genhttp.Context) error {
		if !auth.Allows(ctx, (*UserPolicy).Update, alice) {
			return ctx.String("no")
		}
		if !auth.AllowsAny(ctx, (*UserPolicy).Create) {
			return ctx.String("no create")
		}
		return auth.Ensure(ctx, (*UserPolicy).Update, alice)
	})

	status, _ := get(t, kernel, "/check")
	assert.Equal(t, 200, status)

	actingAs = 2
	kernel.Router().Get("/ensure", func(ctx *genhttp.Context) error {
		return auth.Ensure(ctx, (*UserPolicy).Update, alice)
	})
	status, _ = get(t, kernel, "/ensure")
	assert.Equal(t, 403, status)
}

// A typed check names the policy's method, so the policy answers: an
// ability defined on the gate under the same name must not answer for it.
func TestTypedChecksAskThePolicyNotADefinedAbility(t *testing.T) {
	actingAs := int64(2) // not alice, so UserPolicy.Update refuses
	kernel := typedApp(t, &actingAs, func(gate *auth.Gate) {
		require.NoError(t, auth.RegisterPolicy[User](gate, &UserPolicy{}))
		gate.Define("update", func(user auth.Authenticatable, args ...any) bool { return true })
	})

	alice := &User{Model: database.Model{ID: 1}}
	kernel.Router().Get("/users/{user}/edit", func(ctx *genhttp.Context) error {
		return ctx.String("edit")
	}, auth.Authorize((*UserPolicy).Update, "user"))
	kernel.Router().Get("/allows", func(ctx *genhttp.Context) error {
		if auth.Allows(ctx, (*UserPolicy).Update, alice) {
			return ctx.String("allowed")
		}
		return auth.Ensure(ctx, (*UserPolicy).Update, alice)
	})

	status, _ := get(t, kernel, "/users/1/edit")
	assert.Equal(t, 403, status, "Authorize")
	status, _ = get(t, kernel, "/allows")
	assert.Equal(t, 403, status, "Allows and Ensure")
}

func TestAuthenticatedResolvesTheGuardItself(t *testing.T) {
	actingAs := int64(0)
	kernel := typedApp(t, &actingAs, nil)

	kernel.Router().Get("/dashboard", func(ctx *genhttp.Context) error {
		return ctx.String("dashboard")
	}, auth.Authenticated(auth.Options{RedirectTo: "/login"}))
	kernel.Router().Get("/api/me", func(ctx *genhttp.Context) error {
		return ctx.String("me")
	}, auth.Authenticated())

	status, location := get(t, kernel, "/dashboard", "Accept", "text/html")
	assert.Equal(t, 302, status)
	assert.Equal(t, "/login", location)

	status, _ = get(t, kernel, "/api/me", "Accept", "application/json")
	assert.Equal(t, 401, status)

	actingAs = 1
	status, _ = get(t, kernel, "/dashboard")
	assert.Equal(t, 200, status, "a signed-in user is let through")
}

func TestAuthenticatedReportsAnUnknownGuard(t *testing.T) {
	kernel := typedApp(t, nil, nil)
	kernel.Router().Get("/x", func(ctx *genhttp.Context) error {
		return ctx.String("x")
	}, auth.Authenticated(auth.Options{Guard: "nope"}))

	status, _ := get(t, kernel, "/x")
	assert.Equal(t, 500, status)
}

func TestGuestResolveUsersAndShareGate(t *testing.T) {
	actingAs := int64(1)
	kernel := typedApp(t, &actingAs, registerUserPolicy(t))
	kernel.Use(auth.ResolveUsers(), auth.ShareGate())

	kernel.Router().Get("/login", func(ctx *genhttp.Context) error {
		return ctx.String("form")
	}, auth.Guest("/home"))
	kernel.Router().Get("/can", func(ctx *genhttp.Context) error {
		if ctx.Can("update", &User{Model: database.Model{ID: 1}}) {
			return ctx.String("yes")
		}
		return ctx.Forbidden()
	})

	status, location := get(t, kernel, "/login")
	assert.Equal(t, 302, status, "a signed-in user is sent away from the login form")
	assert.Equal(t, "/home", location)

	status, _ = get(t, kernel, "/can")
	assert.Equal(t, 200, status, "the shared gate answers ctx.Can")
}

// Middleware resolves per application: a second app served by the same
// middleware value sees its own gate, not the first one's.
func TestTypedMiddlewareResolvesPerApplication(t *testing.T) {
	authorize := auth.Authorize((*UserPolicy).Update, "user")

	actingAs := int64(2)
	allowing := typedApp(t, &actingAs, func(gate *auth.Gate) {
		require.NoError(t, auth.RegisterPolicy[User](gate, &UserPolicy{}))
		gate.Before(func(auth.Authenticatable, string, ...any) *bool { yes := true; return &yes })
	})
	allowing.Router().Get("/users/{user}", func(ctx *genhttp.Context) error { return ctx.String("ok") }, authorize)

	refusing := typedApp(t, &actingAs, registerUserPolicy(t))
	refusing.Router().Get("/users/{user}", func(ctx *genhttp.Context) error { return ctx.String("ok") }, authorize)

	status, _ := get(t, allowing, "/users/1")
	assert.Equal(t, 200, status)
	status, _ = get(t, refusing, "/users/1")
	assert.Equal(t, 403, status)
}

// A guard on a route that has no such parameter is a wiring mistake: it
// must say so, not answer every request "not found".
func TestAuthorizeReportsARouteWithoutTheParameter(t *testing.T) {
	actingAs := int64(1)
	kernel := typedApp(t, &actingAs, registerUserPolicy(t))

	kernel.Router().Get("/users/{id}/edit", func(ctx *genhttp.Context) error {
		return ctx.String("edit")
	}, auth.Authorize((*UserPolicy).Update, "user"))

	status, _ := get(t, kernel, "/users/1/edit")
	assert.Equal(t, 500, status)
}
