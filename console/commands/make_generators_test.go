package commands_test

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"testing"

	"github.com/genesysflow/go-genesys/console/cli"
	"github.com/genesysflow/go-genesys/console/commands"
	"github.com/genesysflow/go-genesys/contracts"
	"github.com/genesysflow/go-genesys/foundation"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fixtureModels are the models a generator fixture starts with.
const fixtureModels = `package models

import "github.com/genesysflow/go-genesys/database"

type User struct {
	database.Model
	Name     string ` + "`db:\"name\"`" + `
	Email    string ` + "`db:\"email\"`" + `
	Password string ` + "`db:\"password\"`" + `
}

type Project struct {
	database.Model
	UserID int64  ` + "`db:\"user_id\"`" + `
	Title  string ` + "`db:\"title\"`" + `
}
`

// generatorApp roots an application at a temp directory so generators
// write there. It is a project as `genesys new` leaves it, cut down to
// what the generators read: a go.mod, models, bootstrap/app.go with its
// migrations marker, and routes/web.go.
func generatorApp(t *testing.T) contracts.Application {
	t.Helper()
	base := t.TempDir()
	write := func(path, content string) {
		full := filepath.Join(base, filepath.FromSlash(path))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(content), 0o600))
	}
	write("go.mod", "module example.com/shop\n\ngo 1.26.0\n")
	write("app/models/models.go", fixtureModels)
	write("bootstrap/app.go", `package bootstrap

import (
	"example.com/shop/routes"

	"github.com/genesysflow/go-genesys"
	"github.com/genesysflow/go-genesys/foundation"
)

func App(basePath ...string) *foundation.Application {
	return genesys.Configure(basePath...).
		WithRouting(func(routing *genesys.Routing) {
			routing.Web(routes.Web)
		}).
		WithMigrations(
			// DO NOT DELETE: Add new migrations here
		).
		Create()
}
`)
	write("routes/web.go", `package routes

import "github.com/genesysflow/go-genesys/http"

func Web(r *http.Router) {
	r.Get("/", func(ctx *http.Context) error { return nil })
}
`)

	app := foundation.New(base)
	require.NoError(t, app.Boot())
	return app
}

// read returns a generated file's contents.
func read(t *testing.T, app contracts.Application, path string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(app.BasePath(), filepath.FromSlash(path)))
	require.NoError(t, err, "%s should have been generated", path)
	return string(content)
}

func TestMakeGenerators(t *testing.T) {
	cases := []struct {
		command  func(contracts.Application) *cli.Command
		argument string
		path     string
		contains []string
	}{
		{commands.MakeMailCommand, "OrderShipped", "app/mail/order_shipped_mail.go", []string{"package mail", "OrderShippedMail"}},
		{commands.MakeNotificationCommand, "InvoicePaid", "app/notifications/invoice_paid.go", []string{"package notifications", "type InvoicePaid struct"}},
		{commands.MakeFactoryCommand, "User", "database/factories/user_factory.go", []string{"package factories", "UserFactory", "*models.User"}},
		{commands.MakeResourceCommand, "User", "app/resources/user_resource.go", []string{"package resources", "UserResource", "*models.User"}},
		{commands.MakeRuleCommand, "Uppercase", "app/rules/uppercase_rule.go", []string{"package rules", "UppercaseRule"}},
		{commands.MakeObserverCommand, "User", "app/observers/user_observer.go", []string{"package observers", "UserObserver"}},
		{commands.MakeCastCommand, "Money", "app/casts/money_cast.go", []string{"package casts", "MoneyCast"}},
		{commands.MakeScopeCommand, "Active", "app/scopes/active_scope.go", []string{"package scopes", "ActiveScope"}},
		{commands.MakeChannelCommand, "Order", "app/broadcasting/order_channel.go", []string{"package broadcasting", "OrderChannel"}},
		{commands.MakeExceptionCommand, "PaymentFailed", "app/exceptions/payment_failed_exception.go", []string{"package exceptions", "PaymentFailedException"}},
		{commands.MakeEnumCommand, "OrderStatus", "app/enums/order_status.go", []string{"package enums", "OrderStatus"}},
		{commands.MakePolicyCommand, "Project", "app/policies/project_policy.go", []string{"package policies", "ProjectPolicy", "*models.Project"}},
	}

	for _, testCase := range cases {
		t.Run(testCase.path, func(t *testing.T) {
			app := generatorApp(t)

			out, err := runCommand(t, app, testCase.command(app), testCase.argument)
			require.NoError(t, err)
			assert.Contains(t, out, testCase.path)

			full := filepath.Join(app.BasePath(), filepath.FromSlash(testCase.path))
			content := read(t, app, testCase.path)
			for _, want := range testCase.contains {
				assert.Contains(t, content, want)
			}

			// A stub that does not parse is worse than no stub: the user
			// has to debug the generator instead of writing code.
			_, parseErr := parser.ParseFile(token.NewFileSet(), full, content, parser.AllErrors)
			assert.NoError(t, parseErr, "generated Go should parse")
		})
	}
}

// A generator must never overwrite work in progress.
func TestMakeGeneratorRefusesToOverwrite(t *testing.T) {
	app := generatorApp(t)

	_, err := runCommand(t, app, commands.MakeMailCommand(app), "OrderShipped")
	require.NoError(t, err)

	path := filepath.Join(app.BasePath(), "app", "mail", "order_shipped_mail.go")
	require.NoError(t, os.WriteFile(path, []byte("package mail // edited"), 0o600))

	_, err = runCommand(t, app, commands.MakeMailCommand(app), "OrderShipped")
	require.Error(t, err)

	content, readErr := os.ReadFile(path)
	require.NoError(t, readErr)
	assert.Contains(t, string(content), "edited", "the existing file must be left alone")
}

// make:test writes a Go test file, which has to end in _test.go to be
// compiled as one - and booting the application, not referring to a
// kernel nobody declared.
func TestMakeTestCommand(t *testing.T) {
	app := generatorApp(t)

	out, err := runCommand(t, app, commands.MakeTestCommand(app), "CreatesUser")
	require.NoError(t, err)
	assert.Contains(t, out, "_test.go")

	path := filepath.Join(app.BasePath(), "tests", "creates_user_test.go")
	content := read(t, app, "tests/creates_user_test.go")

	assert.Contains(t, content, "func TestCreatesUser(t *testing.T)")
	assert.Contains(t, content, `"example.com/shop/bootstrap"`)
	assert.Contains(t, content, "apptest.Boot(t, bootstrap.App)")
	assert.Contains(t, content, "app.HTTP().Get(")
	assert.NotContains(t, content, "kernel")
	_, parseErr := parser.ParseFile(token.NewFileSet(), path, content, parser.AllErrors)
	assert.NoError(t, parseErr)
}

// make:test LinksTest is TestLinks in links_test.go, not TestLinksTest in
// links_test_test.go.
func TestMakeTestDropsATestSuffix(t *testing.T) {
	app := generatorApp(t)

	_, err := runCommand(t, app, commands.MakeTestCommand(app), "LinksTest")
	require.NoError(t, err)

	content := read(t, app, "tests/links_test.go")
	assert.Contains(t, content, "func TestLinks(t *testing.T)")
	assert.NoFileExists(t, filepath.Join(app.BasePath(), "tests", "links_test_test.go"))
}

// make:view writes an HTML template at the dot-notation name the view
// layer resolves.
func TestMakeViewCommand(t *testing.T) {
	app := generatorApp(t)

	out, err := runCommand(t, app, commands.MakeViewCommand(app), "users.index")
	require.NoError(t, err)
	assert.Contains(t, out, "users/index.html")

	assert.Contains(t, read(t, app, "resources/views/users/index.html"), "users.index")
}

func TestMakeComponentCommand(t *testing.T) {
	app := generatorApp(t)

	_, err := runCommand(t, app, commands.MakeComponentCommand(app), "alert")
	require.NoError(t, err)

	assert.Contains(t, read(t, app, "resources/views/components/alert.html"), "component")
}

// A view name may not escape the views directory.
func TestMakeViewRejectsTraversal(t *testing.T) {
	app := generatorApp(t)

	_, err := runCommand(t, app, commands.MakeViewCommand(app), "../../etc/passwd")
	require.Error(t, err)

	_, statErr := os.Stat(filepath.Join(filepath.Dir(app.BasePath()), "etc"))
	assert.True(t, os.IsNotExist(statErr), "nothing should be written outside the views directory")
}
