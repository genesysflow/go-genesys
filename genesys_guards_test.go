package genesys

import (
	"sync"
	"testing"

	"github.com/genesysflow/go-genesys/auth"
	"github.com/genesysflow/go-genesys/http"
	"github.com/genesysflow/go-genesys/providers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// noUsers is a user provider with nobody in it: enough for the session
// guard to be registered.
type noUsers struct{}

func (noUsers) RetrieveByID(any) (auth.Authenticatable, error) { return nil, auth.ErrUserNotFound }
func (noUsers) RetrieveByCredentials(map[string]any) (auth.Authenticatable, error) {
	return nil, auth.ErrUserNotFound
}

func guardedApp(t *testing.T, middleware func(*Middleware), routes func(*http.Router)) *Builder {
	t.Helper()
	b := Configure(t.TempDir()).WithAuth(noUsers{}).WithRouting(func(routing *Routing) {
		routing.Web(routes)
	})
	if middleware != nil {
		b = b.WithMiddleware(middleware)
	}
	return b
}

func ok(*http.Context) error { return nil }

// A misspelt guard used to 500 every request the route guarded:
// "auth: guard [wbe] is not registered". It now stops serve and
// route:list, naming the guards there are.
func TestAMisspeltGuardStopsTheBoot(t *testing.T) {
	cases := map[string]struct {
		middleware func(*Middleware)
		routes     func(*http.Router)
		want       string
	}{
		"Authenticated": {
			routes: func(r *http.Router) {
				r.Middleware(auth.Authenticated(auth.Options{Guard: "wbe"})).Group(func(r *http.Router) {
					r.Get("/dashboard", ok)
				})
			},
			want: "auth.Authenticated: auth: guard [wbe] is not registered (registered: web)",
		},
		"Guest on a route": {
			routes: func(r *http.Router) { r.Get("/login", ok, auth.Guest("/", "wbe")) },
			want:   "auth.Guest: auth: guard [wbe] is not registered (registered: web)",
		},
		"ResolveUsers in the global middleware": {
			middleware: func(m *Middleware) { m.Append(auth.ResolveUsers("wbe")) },
			routes:     func(r *http.Router) { r.Get("/", ok) },
			want:       "auth.ResolveUsers: auth: guard [wbe] is not registered (registered: web)",
		},
		"sanctum without a database": {
			routes: func(r *http.Router) {
				r.Get("/api/me", ok, auth.Authenticated(auth.Options{Guard: auth.GuardSanctum}))
			},
			want: "auth.Authenticated: auth: guard [sanctum] is not registered (registered: web)",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := providers.HTTPKernel(guardedApp(t, tc.middleware, tc.routes).Create())
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

// The guards that are registered pass, by name or as the default.
func TestRegisteredGuardsBoot(t *testing.T) {
	_, err := providers.HTTPKernel(guardedApp(t,
		func(m *Middleware) { m.Append(auth.ResolveUsers()) },
		func(r *http.Router) {
			r.Get("/dashboard", ok, auth.Authenticated(auth.Options{Guard: auth.GuardWeb}))
			r.Get("/login", ok, auth.Guest("/"))
		}).Create())
	require.NoError(t, err)
}

// Applications booted side by side check their own guards: one app's
// route files never see another's checks.
func TestGuardChecksBelongToTheirOwnApplication(t *testing.T) {
	var wg sync.WaitGroup
	errs := make([]error, 16)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			guard := auth.GuardWeb
			if i%2 == 1 {
				guard = "wbe"
			}
			_, errs[i] = providers.HTTPKernel(guardedApp(t, nil, func(r *http.Router) {
				r.Get("/dashboard", ok, auth.Authenticated(auth.Options{Guard: guard}))
			}).Create())
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if i%2 == 1 {
			assert.ErrorContains(t, err, "guard [wbe]", i)
		} else {
			assert.NoError(t, err, i)
		}
	}
}

// A DefaultGuard no provider registers stops the boot.
func TestAMisspeltDefaultGuardStopsTheBoot(t *testing.T) {
	app := Configure(t.TempDir()).
		WithProviders(&providers.AuthServiceProvider{UserProvider: noUsers{}, DefaultGuard: "wbe"}).
		Create()
	err := app.Boot()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "auth: DefaultGuard: auth: guard [wbe] is not registered (registered: web)")
}

type note struct{ ID uint }

type notePolicy struct{}

func (notePolicy) Update(auth.Authenticatable, *note) bool { return true }
func (notePolicy) Create(auth.Authenticatable) bool        { return true }

// A route guarded by a policy that is not registered for its model used
// to 500 every request; it now stops the boot.
func TestAnUnregisteredPolicyOnARouteStopsTheBoot(t *testing.T) {
	_, err := providers.HTTPKernel(guardedApp(t, nil, func(r *http.Router) {
		r.Put("/notes/{note}", ok, auth.Authorize((notePolicy).Update, "note"))
		r.Post("/notes", ok, auth.AuthorizeAny((notePolicy).Create))
	}).Create())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "auth.Authorize: auth: no policy is registered for genesys.note")
	assert.Contains(t, err.Error(), "auth.AuthorizeAny: auth: genesys.notePolicy is not registered as the policy of any model")

	_, err = providers.HTTPKernel(guardedApp(t, nil, func(r *http.Router) {
		r.Put("/notes/{note}", ok, auth.Authorize((notePolicy).Update, "note"))
		r.Post("/notes", ok, auth.AuthorizeAny((notePolicy).Create))
	}).WithPolicies(auth.PolicyFor[note](notePolicy{})).Create())
	require.NoError(t, err)
}
