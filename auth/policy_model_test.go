package auth_test

import (
	"testing"

	"github.com/genesysflow/go-genesys/auth"
	"github.com/genesysflow/go-genesys/database"
	genhttp "github.com/genesysflow/go-genesys/http"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type Project struct{ database.Model }

type valuePolicy struct{}

func (valuePolicy) Update(user auth.Authenticatable, post Post) bool { return true }

// A policy registered for a model its abilities do not take could never
// be asked about the model it was written for: registration says so.
func TestRegisterPolicyRefusesAPolicyForAnotherModel(t *testing.T) {
	gate := auth.NewGate()
	err := auth.RegisterPolicy[Project](gate, &PostPolicy{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "is registered for auth_test.Project")
	assert.Contains(t, err.Error(), "takes *auth_test.Post")

	// The model as a struct or a pointer both fit.
	require.NoError(t, auth.RegisterPolicy[Post](gate, &PostPolicy{}))
	require.NoError(t, auth.RegisterPolicy[Post](gate, valuePolicy{}))
}

// PolicyFor binds the same way, for the builder.
func TestPolicyForBinding(t *testing.T) {
	gate := auth.NewGate()
	binding := auth.PolicyFor[Post](&PostPolicy{})
	assert.Equal(t, "auth_test.Post", binding.Model())
	require.NoError(t, binding.Register(gate))
	assert.True(t, gate.Allows(nil, "view", &Post{}))

	require.Error(t, auth.PolicyFor[Project](&PostPolicy{}).Register(gate))
	require.Error(t, auth.PolicyBinding{}.Register(gate))
}

// The handler takes the model Authorize loaded instead of querying for
// it again: deleted in between, it is still the one the policy saw.
func TestAuthorizedModelReusesTheModelAuthorizeLoaded(t *testing.T) {
	actingAs := int64(1)
	kernel := typedApp(t, &actingAs, registerUserPolicy(t))

	var got *User
	kernel.Router().Get("/users/{user}/edit", func(ctx *genhttp.Context) error {
		_, err := database.Default().Statement("DELETE FROM users WHERE id = 1")
		require.NoError(t, err)
		got, err = auth.AuthorizedModel[User](ctx, "user")
		if err != nil {
			return err
		}
		return ctx.String("edit")
	}, auth.Authorize((*UserPolicy).Update, "user"))

	status, _ := get(t, kernel, "/users/1/edit")
	assert.Equal(t, 200, status)
	require.NotNil(t, got)
	assert.EqualValues(t, 1, got.ID)
}

// Without Authorize on the route, it loads the model itself.
func TestAuthorizedModelLoadsWithoutAuthorize(t *testing.T) {
	actingAs := int64(1)
	kernel := typedApp(t, &actingAs, nil)

	var got *User
	kernel.Router().Get("/users/{user}", func(ctx *genhttp.Context) error {
		var err error
		got, err = auth.AuthorizedModel[User](ctx, "user")
		if err != nil {
			return err
		}
		return ctx.String("ok")
	})
	kernel.Router().Get("/people/{user}", func(ctx *genhttp.Context) error {
		var err error
		got, err = auth.AuthorizedModel[User](ctx, "user", "email")
		if err != nil {
			return err
		}
		return ctx.String("ok")
	})

	status, _ := get(t, kernel, "/users/1")
	assert.Equal(t, 200, status)
	require.NotNil(t, got)
	assert.Equal(t, "alice@example.com", got.Email)

	got = nil
	status, _ = get(t, kernel, "/people/alice@example.com")
	assert.Equal(t, 200, status)
	require.NotNil(t, got)

	status, _ = get(t, kernel, "/users/999")
	assert.Equal(t, 404, status)
}
