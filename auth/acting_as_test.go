package auth_test

import (
	"testing"

	"github.com/genesysflow/go-genesys/auth"
	genhttp "github.com/genesysflow/go-genesys/http"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ActingAs authenticates through the guards, so a route behind the auth
// middleware lets the acting user in - with the session guard, the token
// guard and the personal access token guard alike.
func TestActingAsGetsPastEveryGuard(t *testing.T) {
	kernel, sessionGuard, tokenGuard := setupAuthApp(t)
	repo, _ := tokenRepo(t)
	patGuard := auth.NewPersonalAccessTokenGuard("sanctum", repo, auth.NewORMUserProvider[User]())

	echo := func(guard auth.Guard) genhttp.HandlerFunc {
		return func(ctx *genhttp.Context) error {
			user := guard.User(ctx)
			require.NotNil(t, user)
			return ctx.JSONResponse(map[string]any{"id": user.GetAuthIdentifier(), "ctx": auth.UserFrom(ctx) != nil})
		}
	}
	kernel.GET("/session", echo(sessionGuard), auth.Middleware(sessionGuard))
	kernel.GET("/token", echo(tokenGuard), auth.Middleware(tokenGuard))
	kernel.GET("/pat", echo(patGuard), auth.Middleware(patGuard))

	user := &User{Email: "acting@example.com"}
	user.ID = 7

	tc := genhttp.NewTestCase(t, kernel).WithHeader("Accept", "application/json").ActingAs(user)
	for _, path := range []string{"/session", "/token", "/pat"} {
		tc.Get(path).AssertOK().AssertJson(map[string]any{"id": 7, "ctx": true})
	}

	tc.ActingAsGuest()
	for _, path := range []string{"/session", "/token", "/pat"} {
		tc.Get(path).AssertUnauthorized()
	}
}

// Under a personal access token guard, ActingAs holds a token with every
// ability, and ActingAsToken one with exactly those given.
func TestActingAsTokenAbilities(t *testing.T) {
	kernel, _, _ := setupAuthApp(t)
	repo, _ := tokenRepo(t)
	guard := auth.NewPersonalAccessTokenGuard("sanctum", repo, auth.NewORMUserProvider[User]())

	kernel.GET("/read", func(ctx *genhttp.Context) error { return ctx.String("read") },
		auth.Middleware(guard), auth.RequireAbility("posts:read"))
	kernel.DELETE("/posts/1", func(ctx *genhttp.Context) error { return ctx.String("deleted") },
		auth.Middleware(guard), auth.RequireAbility("posts:delete"))

	user := &User{Email: "acting@example.com"}
	user.ID = 1

	tc := genhttp.NewTestCase(t, kernel).WithHeader("Accept", "application/json")

	tc.ActingAs(user)
	tc.Get("/read").AssertOK()
	tc.Delete("/posts/1").AssertOK()

	tc.ActingAsToken(user, "posts:read")
	tc.Get("/read").AssertOK()
	tc.Delete("/posts/1").AssertForbidden()

	tc.ActingAsToken(user)
	tc.Get("/read").AssertForbidden()
}

// The acting user belongs to the test case that set it: another client on
// the same kernel is a guest, and a request cannot claim it by sending the
// header the test case uses.
func TestActingAsIsScopedToItsTestCase(t *testing.T) {
	kernel, sessionGuard, _ := setupAuthApp(t)
	kernel.GET("/private", func(ctx *genhttp.Context) error { return ctx.String("secret") }, auth.Middleware(sessionGuard))
	kernel.GET("/whoami", func(ctx *genhttp.Context) error {
		_, _, acting := genhttp.ActingUser(ctx)
		return ctx.JSONResponse(map[string]any{"acting": acting, "header": ctx.FiberCtx().Get("X-Genesys-Test-Actor")})
	})

	user := &User{Email: "acting@example.com"}
	user.ID = 1

	acting := genhttp.NewTestCase(t, kernel).WithHeader("Accept", "application/json").ActingAs(user)
	other := genhttp.NewTestCase(t, kernel).WithHeader("Accept", "application/json")

	acting.Get("/private").AssertOK()
	other.Get("/private").AssertUnauthorized()

	// The test case's marker never reaches the application as a header.
	acting.Get("/whoami").AssertJson(map[string]any{"acting": true, "header": ""})

	// A request object sent by the acting test case does not carry its
	// identity to a guest that sends the same object.
	shared := genhttp.Get("/private")
	acting.Do(shared).AssertOK()
	other.Do(shared).AssertUnauthorized()

	// A forged marker is just a header.
	other.Do(genhttp.Get("/private").WithHeader("X-Genesys-Test-Actor", "guess")).AssertUnauthorized()
	other.Do(genhttp.Get("/whoami").WithHeader("X-Genesys-Test-Actor", "guess")).
		AssertJson(map[string]any{"acting": false})

	// Application code cannot set it either: the context store's keys are
	// strings, and the marker does not live there.
	kernel.GET("/forge", func(ctx *genhttp.Context) error {
		ctx.Set("genesys.auth.acting", user)
		if sessionGuard.Check(ctx) {
			return ctx.String("forged")
		}
		return ctx.String("guest")
	})
	assert.Equal(t, "guest", other.Get("/forge").BodyString())
}
