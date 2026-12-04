package commands_test

import (
	"bytes"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/genesysflow/go-genesys/clock"
	"github.com/genesysflow/go-genesys/console"
	"github.com/genesysflow/go-genesys/console/cli"
	"github.com/genesysflow/go-genesys/console/commands"
	"github.com/genesysflow/go-genesys/container"
	"github.com/genesysflow/go-genesys/contracts"
	"github.com/genesysflow/go-genesys/foundation"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// runCobra runs a cobra-built generator with argv, returning its output.
func runCobra(t *testing.T, cmd *cobra.Command, argv ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(argv)
	err := cmd.Execute()
	return out.String(), err
}

// migrationFile returns the one migration whose name ends in suffix.
func migrationFile(t *testing.T, app contracts.Application, suffix string) string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(app.BasePath(), "database", "migrations", "*_"+suffix+".go"))
	require.NoError(t, err)
	require.Len(t, matches, 1, "one %s migration", suffix)
	content, err := os.ReadFile(matches[0])
	require.NoError(t, err)
	return string(content)
}

// The table comes from the migration's name, the way Laravel reads it,
// not the whole name.
func TestMakeMigrationReadsTheTableFromItsName(t *testing.T) {
	app := generatorApp(t)

	_, err := runCobra(t, commands.MakeMigrationCommand(app), "create_users_table")
	require.NoError(t, err)
	create := migrationFile(t, app, "create_users_table")
	assert.Contains(t, create, `builder.Create("users",`)
	assert.Contains(t, create, `builder.DropIfExists("users")`)
	assert.NotContains(t, create, `"create_users_table",`)

	for name, table := range map[string]string{
		"add_role_to_users_table":        "users",
		"remove_legacy_from_posts_table": "posts",
		"index_slug_in_articles_table":   "articles",
		"add_votes_to_comments":          "comments",
	} {
		_, err := runCobra(t, commands.MakeMigrationCommand(app), name)
		require.NoError(t, err)
		change := migrationFile(t, app, name)
		assert.Contains(t, change, `builder.Table("`+table+`",`, name)
		assert.NotContains(t, change, "builder.Create(", name)
	}

	_, err = runCobra(t, commands.MakeMigrationCommand(app), "backfill_slugs")
	require.NoError(t, err)
	blank := migrationFile(t, app, "backfill_slugs")
	assert.NotContains(t, blank, "\treturn builder.Create(")
	assert.NotContains(t, blank, "\treturn builder.Table(")
}

func TestMakeMigrationTakesTheTableAsAFlag(t *testing.T) {
	app := generatorApp(t)

	_, err := runCobra(t, commands.MakeMigrationCommand(app), "build_catalogue", "--create=products")
	require.NoError(t, err)
	assert.Contains(t, migrationFile(t, app, "build_catalogue"), `builder.Create("products",`)

	_, err = runCobra(t, commands.MakeMigrationCommand(app), "backfill_prices", "--table=products")
	require.NoError(t, err)
	assert.Contains(t, migrationFile(t, app, "backfill_prices"), `builder.Table("products",`)

	// A flag value is written into Go source, so it has to be a name.
	_, err = runCobra(t, commands.MakeMigrationCommand(app), "sneaky", `--table=x", nil); panic("`)
	require.Error(t, err)
	matches, _ := filepath.Glob(filepath.Join(app.BasePath(), "database", "migrations", "*_sneaky.go"))
	assert.Empty(t, matches)
}

// Migrations made in the same second run in the order they were made:
// each takes the next timestamp past the newest one there.
func TestMakeMigrationTimestampsStrictlyIncrease(t *testing.T) {
	clock.Freeze(t, time.Date(2026, 12, 4, 20, 54, 39, 0, time.UTC))
	app := generatorApp(t)

	for _, name := range []string{"create_users_table", "create_monitors_table", "create_checks_table"} {
		_, err := runCobra(t, commands.MakeMigrationCommand(app), name)
		require.NoError(t, err)
	}

	entries, err := os.ReadDir(filepath.Join(app.BasePath(), "database", "migrations"))
	require.NoError(t, err)
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	assert.Equal(t, []string{
		"2026_12_04_205439_create_users_table.go",
		"2026_12_04_205440_create_monitors_table.go",
		"2026_12_04_205441_create_checks_table.go",
	}, names, "run in name order, they run in the order they were made")

	// And each is registered in that order.
	bootstrap := read(t, app, "bootstrap/app.go")
	assert.Less(t, strings.Index(bootstrap, "CreateUsersTable"), strings.Index(bootstrap, "CreateMonitorsTable"))
	assert.Less(t, strings.Index(bootstrap, "CreateMonitorsTable"), strings.Index(bootstrap, "CreateChecksTable"))

	// The same name twice would declare the same type twice.
	_, err = runCobra(t, commands.MakeMigrationCommand(app), "create_users_table")
	assert.ErrorContains(t, err, "already exists")
}

// A second policy, factory or resource in the same package compiles:
// each references the real model and declares nothing at package level
// but its own type.
func TestModelGeneratorsReferenceTheRealModel(t *testing.T) {
	app := generatorApp(t)

	for _, run := range []struct {
		command func(contracts.Application) *cli.Command
		args    []string
		path    string
		model   string
	}{
		{commands.MakePolicyCommand, []string{"ProjectPolicy"}, "app/policies/project_policy.go", "models.Project"},
		{commands.MakePolicyCommand, []string{"Admin", "--model=User"}, "app/policies/admin_policy.go", "models.User"},
		{commands.MakeFactoryCommand, []string{"Project"}, "database/factories/project_factory.go", "models.Project"},
		{commands.MakeFactoryCommand, []string{"User"}, "database/factories/user_factory.go", "models.User"},
		{commands.MakeResourceCommand, []string{"Project"}, "app/resources/project_resource.go", "models.Project"},
		{commands.MakeResourceCommand, []string{"User"}, "app/resources/user_resource.go", "models.User"},
	} {
		_, err := runCommand(t, app, run.command(app), run.args...)
		require.NoError(t, err, run.path)

		content := read(t, app, run.path)
		assert.Contains(t, content, `"example.com/shop/app/models"`, run.path)
		assert.Contains(t, content, run.model, run.path)
		assert.NotContains(t, content, "type model", run.path)
		assert.NotContains(t, content, "\nfunc owns(", run.path)
		assert.NotContains(t, content, "\nvar fake", run.path)
	}

	// Ownership is checked against a field the model declares.
	assert.Contains(t, read(t, app, "app/policies/project_policy.go"), "project.UserID == id")
	// The factory fills only fields the model has.
	user := read(t, app, "database/factories/user_factory.go")
	assert.Contains(t, user, "Name:  fake.Name()")
	assert.Contains(t, user, "Email: fake.Email()")
	assert.NotContains(t, read(t, app, "database/factories/project_factory.go"), "Email:")
}

// Without a model a policy holds the abilities that need none; a factory
// or resource, which cannot exist without one, says how to make it.
func TestModelGeneratorsWithoutAModel(t *testing.T) {
	app := generatorApp(t)

	_, err := runCommand(t, app, commands.MakePolicyCommand(app), "Billing")
	require.NoError(t, err)
	policy := read(t, app, "app/policies/billing_policy.go")
	assert.Contains(t, policy, "func (p *BillingPolicy) ViewAny(")
	assert.NotContains(t, policy, "models.")

	_, err = runCommand(t, app, commands.MakeFactoryCommand(app), "Invoice")
	assert.ErrorContains(t, err, "make:model Invoice")
	assert.NoFileExists(t, filepath.Join(app.BasePath(), "database", "factories", "invoice_factory.go"))

	_, err = runCommand(t, app, commands.MakeResourceCommand(app), "Invoice", "--model=Invoice")
	assert.ErrorContains(t, err, "make:model Invoice")
}

// -r is an HTML resource controller: the model bound from {param},
// validated form requests, views. --api is the JSON one.
func TestMakeResourceController(t *testing.T) {
	app := generatorApp(t)

	_, err := runCobra(t, commands.MakeControllerCommand(app), "ProjectController", "-r")
	require.NoError(t, err)
	html := read(t, app, "app/controllers/project_controller.go")
	for _, want := range []string{
		`http.BindModel[models.Project](ctx, "project")`,
		"http.ValidateRequest[StoreProjectRequest](ctx)",
		"http.ValidateRequest[UpdateProjectRequest](ctx)",
		`ctx.View("projects.index"`,
		`ctx.View("projects.edit"`,
		// Registered in one line, with the parameter BindModel reads; and
		// a controller that drifts from the interface fails to compile.
		`r.ResourceParam("projects", "project", &controllers.ProjectController{})`,
		"var _ http.ResourceController = (*ProjectController)(nil)",
		`ctx.RedirectToRoute("projects.index")`,
	} {
		assert.Contains(t, html, want)
	}
	for _, unwanted := range []string{"/:id", `ctx.Param("id")`, "c.Success("} {
		assert.NotContains(t, html, unwanted)
	}

	_, err = runCobra(t, commands.MakeControllerCommand(app), "UserController", "--api")
	require.NoError(t, err)
	api := read(t, app, "app/controllers/user_controller.go")
	for _, want := range []string{
		`http.BindModel[models.User](ctx, "user")`,
		"http.ValidateRequest[StoreUserRequest](ctx)",
		"ctx.Created(user)",
		"ctx.NoContent()",
		`r.APIResourceParam("users", "user", &controllers.UserController{})`,
		"var _ http.APIResourceController = (*UserController)(nil)",
	} {
		assert.Contains(t, api, want)
	}
	assert.NotContains(t, api, "ctx.View(")

	// A resource controller for a model that is not there is refused.
	_, err = runCobra(t, commands.MakeControllerCommand(app), "InvoiceController", "-r")
	assert.ErrorContains(t, err, "make:model Invoice")
}

// make:command writes a cli.Command for WithCommands, named the way
// commands are named.
func TestMakeCommandNamesTheCommandWithColons(t *testing.T) {
	app := generatorApp(t)

	_, err := runCobra(t, commands.MakeCommandCommand(app), "MonitorsAdd")
	require.NoError(t, err)
	command := read(t, app, "app/console/monitors_add.go")
	assert.Contains(t, command, "func MonitorsAddCommand() *cli.Command")
	assert.Contains(t, command, `Name:        "monitors:add"`)
	assert.Contains(t, command, "WithCommands(console.MonitorsAddCommand())")
	assert.NotContains(t, command, "cobra")
	assert.NotContains(t, command, "monitors_add\"")

	_, err = runCobra(t, commands.MakeCommandCommand(app), "reports:send-weekly")
	require.NoError(t, err)
	assert.Contains(t, read(t, app, "app/console/reports_send_weekly.go"), `Name:        "reports:send-weekly"`)

	_, err = runCobra(t, commands.MakeCommandCommand(app), "Prune", "--command=Bad Name")
	assert.Error(t, err)
}

// make:job and make:notification take the name as given; the job points
// at WithJobs, the seeder at WithSeeders, and the event needs no Name.
func TestGeneratorNamesAndRegistrationHints(t *testing.T) {
	app := generatorApp(t)

	_, err := runCobra(t, commands.MakeJobCommand(app), "CheckMonitor")
	require.NoError(t, err)
	job := read(t, app, "app/jobs/check_monitor.go")
	assert.Contains(t, job, "type CheckMonitor struct")
	assert.Contains(t, job, "WithJobs(&jobs.CheckMonitor{})")
	assert.NotContains(t, job, "queue.Register[")

	_, err = runCommand(t, app, commands.MakeNotificationCommand(app), "MonitorStatusChanged")
	require.NoError(t, err)
	assert.Contains(t, read(t, app, "app/notifications/monitor_status_changed.go"), "type MonitorStatusChanged struct")

	_, err = runCobra(t, commands.MakeSeederCommand(app), "Demo")
	require.NoError(t, err)
	seeder := read(t, app, "database/seeders/demo_seeder.go")
	assert.Contains(t, seeder, "WithSeeders(")
	assert.NotContains(t, seeder, "SeedServiceProvider")

	_, err = runCobra(t, commands.MakeEventCommand(app), "MonitorWentDown")
	require.NoError(t, err)
	event := read(t, app, "app/events/monitor_went_down.go")
	assert.Contains(t, event, "type MonitorWentDown struct")
	assert.NotContains(t, event, "func (e *MonitorWentDown) Name()", "its name is its type's, as events.md says")
	assert.Contains(t, event, "events.Emit(")
}

// make:request uses typed rules, as AGENTS.md recommends.
func TestMakeRequestUsesTypedRules(t *testing.T) {
	app := generatorApp(t)

	_, err := runCobra(t, commands.MakeRequestCommand(app), "StorePost")
	require.NoError(t, err)
	request := read(t, app, "app/requests/store_post_request.go")
	assert.Contains(t, request, "func (r *StorePostRequest) Rules() validation.Rules")
	assert.Contains(t, request, "validation.Field(&r.Name, rule.Required()")
	assert.NotContains(t, request, "validate:")
}

func TestMakeEnumWithValues(t *testing.T) {
	app := generatorApp(t)

	_, err := runCommand(t, app, commands.MakeEnumCommand(app), "TaskStatus", "--values=todo,in_progress,done")
	require.NoError(t, err)
	enum := read(t, app, "app/enums/task_status.go")
	for _, want := range []string{
		`TaskStatusTodo       TaskStatus = "todo"`,
		`TaskStatusInProgress TaskStatus = "in_progress"`,
		`TaskStatusDone       TaskStatus = "done"`,
		"func TaskStatusValues() []TaskStatus",
		"func (e TaskStatus) IsValid() bool",
		"rule.In(enums.TaskStatusValues()...)",
	} {
		assert.Contains(t, enum, want)
	}
	assert.NotContains(t, enum, "Unknown")

	_, err = runCommand(t, app, commands.MakeEnumCommand(app), "Bad", `--values=a"b`)
	assert.Error(t, err)
}

// make:model -a writes the model and every companion.
func TestMakeModelWithCompanions(t *testing.T) {
	app := generatorApp(t)

	_, err := runCobra(t, commands.MakeModelCommand(app), "Invoice", "-a")
	require.NoError(t, err)

	assert.Contains(t, read(t, app, "app/models/invoice.go"), "type Invoice struct")
	assert.Contains(t, migrationFile(t, app, "create_invoices_table"), `builder.Create("invoices",`)
	assert.Contains(t, read(t, app, "database/factories/invoice_factory.go"), "*models.Invoice")
	assert.Contains(t, read(t, app, "database/seeders/invoice_seeder.go"), "func InvoiceSeeder()")
	assert.Contains(t, read(t, app, "app/policies/invoice_policy.go"), "*models.Invoice")
	assert.Contains(t, read(t, app, "app/controllers/invoice_controller.go"), "http.BindModel[models.Invoice]")
	assert.Contains(t, read(t, app, "app/models/tables_gen.go"), "Invoices")

	app = generatorApp(t)
	_, err = runCobra(t, commands.MakeModelCommand(app), "Invoice", "-m", "-f", "-c")
	require.NoError(t, err)
	assert.FileExists(t, filepath.Join(app.BasePath(), "database", "factories", "invoice_factory.go"))
	assert.FileExists(t, filepath.Join(app.BasePath(), "app", "controllers", "invoice_controller.go"))
	assert.NoFileExists(t, filepath.Join(app.BasePath(), "app", "policies", "invoice_policy.go"))
	migrationFile(t, app, "create_invoices_table")
}

// Every make:* command the application's CLI has, the genesys binary
// has too, from the same implementation.
func TestGeneratorsCoverEveryMakeCommand(t *testing.T) {
	app := foundation.New(t.TempDir())
	require.NoError(t, app.Register(&console.ConsoleServiceProvider{}))
	require.NoError(t, app.Boot())
	kernel, err := container.Resolve[*console.Kernel](app)
	require.NoError(t, err)

	var inApp []string
	for _, command := range kernel.RootCommand().Commands() {
		if strings.HasPrefix(command.Name(), "make:") {
			inApp = append(inApp, command.Name())
		}
	}
	var inBinary []string
	for _, command := range commands.Generators(func() (string, error) { return t.TempDir(), nil }) {
		inBinary = append(inBinary, command.Name())
	}
	slices.Sort(inApp)
	slices.Sort(inBinary)
	require.NotEmpty(t, inApp)
	assert.Equal(t, inApp, inBinary)
}

// The genesys binary's generators write into the project they are given,
// not the working directory.
func TestGeneratorsWriteIntoTheProjectRoot(t *testing.T) {
	app := generatorApp(t)
	root := func() (string, error) { return app.BasePath(), nil }

	var makeJob *cobra.Command
	for _, command := range commands.Generators(root) {
		if command.Name() == "make:job" {
			makeJob = command
		}
	}
	require.NotNil(t, makeJob)
	_, err := runCobra(t, makeJob, "Ping")
	require.NoError(t, err)
	assert.FileExists(t, filepath.Join(app.BasePath(), "app", "jobs", "ping.go"))
}

// A model whose lowercased name is a keyword or a name the controller
// already uses gets a variable that compiles and does not clash; the
// view key stays the model's name.
func TestMakeResourceControllerNamesItsVariableSafely(t *testing.T) {
	app := generatorApp(t)
	extra := filepath.Join(app.BasePath(), "app", "models", "extra.go")
	require.NoError(t, os.WriteFile(extra, []byte("package models\n\ntype Type struct{ ID int64 }\n\ntype Req struct{ ID int64 }\n"), 0o600))

	_, err := runCobra(t, commands.MakeControllerCommand(app), "TypeController", "-r")
	require.NoError(t, err)
	html := read(t, app, "app/controllers/type_controller.go")
	_, err = parser.ParseFile(token.NewFileSet(), "type_controller.go", html, 0)
	require.NoError(t, err, "the generated controller must parse:\n%s", html)
	assert.Contains(t, html, "typeModel, err := http.BindModel[models.Type]")
	assert.Contains(t, html, `map[string]any{"type": typeModel}`)

	_, err = runCobra(t, commands.MakeControllerCommand(app), "ReqController", "--api")
	require.NoError(t, err)
	api := read(t, app, "app/controllers/req_controller.go")
	_, err = parser.ParseFile(token.NewFileSet(), "req_controller.go", api, 0)
	require.NoError(t, err, "the generated controller must parse:\n%s", api)
	assert.Contains(t, api, "reqModel := &models.Req{}")
	assert.Contains(t, api, "req.Fill(reqModel)")
}
