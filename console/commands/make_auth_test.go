package commands_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/genesysflow/go-genesys/console/commands"
	"github.com/genesysflow/go-genesys/view"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMakeAuthScaffolding(t *testing.T) {
	app := generatorApp(t)

	out, err := runCommand(t, app, commands.MakeAuthCommand(app))
	require.NoError(t, err)
	assert.Contains(t, out, "auth")

	for _, path := range []string{
		"app/http/auth/controller.go",
		"app/http/auth/requests.go",
		"app/http/auth/routes.go",
		"app/http/auth/wiring.go",
		"resources/views/auth/login.html",
		"resources/views/auth/register.html",
		"resources/views/auth/forgot_password.html",
		"resources/views/auth/reset_password.html",
		"resources/views/layouts/app.html",
		"config/view.yaml",
	} {
		_, statErr := os.Stat(filepath.Join(app.BasePath(), filepath.FromSlash(path)))
		assert.NoError(t, statErr, "%s should be generated", path)
	}
}

// make:auth writes what the flows need and the application lacks: the
// User model, a users table with a remember_token column, and the reset
// tokens table, each registered.
func TestMakeAuthWritesTheUserModelAndMigrations(t *testing.T) {
	app := generatorApp(t)
	// No User model yet.
	require.NoError(t, os.WriteFile(filepath.Join(app.BasePath(), "app", "models", "models.go"),
		[]byte("package models\n"), 0o600))

	_, err := runCommand(t, app, commands.MakeAuthCommand(app))
	require.NoError(t, err)

	user := read(t, app, "app/models/user.go")
	assert.Contains(t, user, "type User struct")
	assert.Contains(t, user, "func (u *User) GetAuthPassword() string")
	assert.Contains(t, read(t, app, "app/models/tables_gen.go"), "Users", "the unique rule needs the descriptor")

	users := migrationFile(t, app, "create_users_table")
	assert.Contains(t, users, `builder.Create("users",`)
	assert.Contains(t, users, `table.String("remember_token", 100).Nullable()`)
	assert.Contains(t, migrationFile(t, app, "create_password_reset_tokens_table"), `builder.Create("password_reset_tokens",`)

	bootstrap := read(t, app, "bootstrap/app.go")
	assert.Contains(t, bootstrap, "&m.CreateUsersTable{}")
	assert.Contains(t, bootstrap, "&m.CreatePasswordResetTokensTable{}")
}

// An application that has a User model keeps it.
func TestMakeAuthKeepsAnExistingUserModel(t *testing.T) {
	app := generatorApp(t)

	_, err := runCommand(t, app, commands.MakeAuthCommand(app))
	require.NoError(t, err)
	assert.NoFileExists(t, filepath.Join(app.BasePath(), "app", "models", "user.go"))
}

// The scaffolding is wired in: WithAuth turns the session guard on, and
// routes/web.go registers the routes through wiring.go, which resolves
// the StatefulGuard from the auth manager - nobody type-asserts a facade.
func TestMakeAuthWiresItselfIn(t *testing.T) {
	app := generatorApp(t)

	out, err := runCommand(t, app, commands.MakeAuthCommand(app))
	require.NoError(t, err)
	assert.Contains(t, out, "Updated: bootstrap/app.go")
	assert.Contains(t, out, "Updated: routes/web.go")

	bootstrap := read(t, app, "bootstrap/app.go")
	assert.Contains(t, bootstrap, "WithAuth(genesysauth.NewORMUserProvider[models.User]())")
	assert.Contains(t, bootstrap, `genesysauth "github.com/genesysflow/go-genesys/auth"`)
	assert.Contains(t, bootstrap, `"example.com/shop/app/models"`)

	web := read(t, app, "routes/web.go")
	assert.Contains(t, web, "appauth.RegisterRoutes(r)")
	assert.Contains(t, web, `appauth "example.com/shop/app/http/auth"`)

	wiring := read(t, app, "app/http/auth/wiring.go")
	assert.Contains(t, wiring, "container.Resolve[*genesysauth.Manager](app)")
	assert.Contains(t, wiring, "guard.(genesysauth.StatefulGuard)")
	assert.Contains(t, wiring, "genesysauth.NewPasswordBroker(")
}

// Registration keeps the validated name, "Remember me" is honoured, and
// a registered address is a validation error, not a UNIQUE-constraint
// 500.
func TestMakeAuthUsesWhatTheFormsCollect(t *testing.T) {
	app := generatorApp(t)
	_, err := runCommand(t, app, commands.MakeAuthCommand(app))
	require.NoError(t, err)

	controller := read(t, app, "app/http/auth/controller.go")
	assert.Contains(t, controller, "Create func(req *RegisterRequest, hashedPassword string)")
	assert.Contains(t, controller, "if req.Remember {")
	assert.Contains(t, controller, "remembering.Remember(ctx, user)")

	assert.Contains(t, read(t, app, "app/http/auth/wiring.go"),
		"&models.User{Name: req.Name, Email: req.Email, Password: hashedPassword}")

	requests := read(t, app, "app/http/auth/requests.go")
	assert.Contains(t, requests, "rule.Unique(models.Users, models.Users.Email)")
	assert.Contains(t, requests, "func (r *RegisterRequest) Rules() validation.Rules")
}

// The views and the controller address routes by name.
func TestMakeAuthUsesRouteNames(t *testing.T) {
	app := generatorApp(t)
	_, err := runCommand(t, app, commands.MakeAuthCommand(app))
	require.NoError(t, err)

	for _, path := range []string{
		"app/http/auth/controller.go",
		"resources/views/auth/login.html",
		"resources/views/auth/register.html",
		"resources/views/auth/forgot_password.html",
		"resources/views/auth/reset_password.html",
	} {
		content := read(t, app, path)
		for _, literal := range []string{`"/login"`, `"/register"`, `"/forgot-password"`, `"/reset-password"`} {
			assert.NotContains(t, content, literal, "%s hard-codes %s", path, literal)
		}
	}
	assert.Contains(t, read(t, app, "resources/views/auth/login.html"), `action="{{route "login"}}"`)
}

// The generated views render through the view layer, inside the
// generated layout, with every helper they call.
func TestMakeAuthViewsRender(t *testing.T) {
	app := generatorApp(t)
	_, err := runCommand(t, app, commands.MakeAuthCommand(app))
	require.NoError(t, err)

	manager := view.NewManager(view.Config{
		Path:   filepath.Join(app.BasePath(), "resources", "views"),
		Layout: "layouts.app",
	})
	manager.SetRouteResolver(func(name string, params ...map[string]any) (string, error) {
		return "/" + name, nil
	})

	for _, name := range []string{"auth.login", "auth.register", "auth.forgot_password", "auth.reset_password"} {
		var out bytes.Buffer
		require.NoError(t, manager.Render(&out, name, map[string]any{"csrf_token": "token"}), name)
		assert.Contains(t, out.String(), "<form", name)
		assert.Contains(t, out.String(), "<!doctype html>", "%s renders inside the layout", name)
	}
}

// The generated forms must carry the CSRF token and repopulate from old
// input, or the scaffolding teaches the wrong thing.
func TestMakeAuthViewsUseTheFrameworkHelpers(t *testing.T) {
	app := generatorApp(t)
	_, err := runCommand(t, app, commands.MakeAuthCommand(app))
	require.NoError(t, err)

	login := read(t, app, "resources/views/auth/login.html")

	assert.Contains(t, login, "csrf_field")
	assert.Contains(t, login, `.old.Get "email"`)
	assert.Contains(t, login, `.errors.First "email"`)
	assert.Contains(t, login, `method="POST"`)

	// The password field must never be repopulated from old input.
	assert.NotContains(t, login, `.old.Get "password"`)
}

// Scaffolding must not overwrite an application's own work.
func TestMakeAuthRefusesToOverwrite(t *testing.T) {
	app := generatorApp(t)
	require.NoError(t, os.MkdirAll(filepath.Join(app.BasePath(), "app", "http", "auth"), 0o755))

	existing := filepath.Join(app.BasePath(), "app", "http", "auth", "controller.go")
	require.NoError(t, os.WriteFile(existing, []byte("package auth // mine"), 0o600))

	_, err := runCommand(t, app, commands.MakeAuthCommand(app))
	require.Error(t, err)

	content, readErr := os.ReadFile(existing)
	require.NoError(t, readErr)
	assert.Contains(t, string(content), "mine")
	assert.NoFileExists(t, filepath.Join(app.BasePath(), "config", "view.yaml"), "nothing is written when one target is taken")
}

// A User model the scaffolding cannot store the form on is refused
// before anything is written.
func TestMakeAuthRefusesAUserModelWithoutItsFields(t *testing.T) {
	app := generatorApp(t)
	require.NoError(t, os.WriteFile(filepath.Join(app.BasePath(), "app", "models", "models.go"),
		[]byte("package models\n\ntype User struct{ Login string }\n"), 0o600))

	_, err := runCommand(t, app, commands.MakeAuthCommand(app))
	assert.ErrorContains(t, err, "models.User has no Name string field")
	assert.NoFileExists(t, filepath.Join(app.BasePath(), "app", "http", "auth", "controller.go"))
}

// The password reset flow has to be able to do the two things it exists
// for: mail the link, and store the new password.
func TestMakeAuthScaffoldsAWorkingPasswordReset(t *testing.T) {
	app := generatorApp(t)
	_, err := runCommand(t, app, commands.MakeAuthCommand(app))
	require.NoError(t, err)

	source := read(t, app, "app/http/auth/controller.go")
	assert.Contains(t, source, "SendLink func(")
	assert.Contains(t, source, "UpdatePassword func(")

	wiring := read(t, app, "app/http/auth/wiring.go")
	assert.Contains(t, wiring, "SendLink: func(email, token string) error {")
	assert.Contains(t, wiring, "UpdatePassword: func(user genesysauth.Authenticatable, hashedPassword string) error {")
}

// An unthrottled login is a password guessed at machine speed. The
// scaffolding rate-limits the endpoints that check a credential.
func TestMakeAuthThrottlesTheCredentialEndpoints(t *testing.T) {
	app := generatorApp(t)
	_, err := runCommand(t, app, commands.MakeAuthCommand(app))
	require.NoError(t, err)

	source := read(t, app, "app/http/auth/routes.go")
	assert.Contains(t, source, "Throttle", "the login route should be rate-limited")
	for _, guarded := range []string{"c.Login", "c.SendResetLink", "c.ResetPassword"} {
		assert.Contains(t, source, guarded)
	}
}
