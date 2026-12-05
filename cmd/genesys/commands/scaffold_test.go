package commands

import (
	"bytes"
	"go/format"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/genesysflow/go-genesys/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newProject scaffolds a project named shop in a temp directory and
// returns its root.
func newProject(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "shop")
	require.NoError(t, createProject(dir, "example.com/shop"))
	return dir
}

func readFile(t *testing.T, root, path string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(path)))
	require.NoError(t, err, "%s should exist", path)
	return string(content)
}

// A new project carries the configuration whose absence would silently
// pick a default: the queue, cache and mail, each with an in-process
// default.
func TestNewProjectConfiguresQueueCacheAndMail(t *testing.T) {
	root := newProject(t)

	cfg := config.New()
	require.NoError(t, cfg.Load(filepath.Join(root, "config")))

	// The keys providers/queue.go, cache.go and mail.go read.
	assert.Equal(t, "sync", cfg.GetString("queue.default"))
	assert.Equal(t, "sync", cfg.GetString("queue.connections.sync.driver"))
	assert.Equal(t, "database", cfg.GetString("queue.connections.database.driver"))
	assert.Equal(t, "jobs", cfg.GetString("queue.connections.database.table"))
	assert.Equal(t, "memory", cfg.GetString("cache.default"))
	assert.Equal(t, "memory", cfg.GetString("cache.stores.memory.driver"))
	assert.Equal(t, "file", cfg.GetString("cache.stores.file.driver"))
	assert.Equal(t, "log", cfg.GetString("mail.driver"))
	assert.Equal(t, "Shop", cfg.GetString("mail.from_name"))
}

// The rest of what a new project needs on day one.
func TestNewProjectScaffold(t *testing.T) {
	root := newProject(t)

	// migrate dumps the schema here; without it every migrate warned.
	assert.FileExists(t, filepath.Join(root, "database", "schema", ".gitkeep"))

	gitignore := readFile(t, root, ".gitignore")
	for _, ignored := range []string{"storage/database.sqlite", "*.sqlite-wal", "*.sqlite-shm"} {
		assert.Contains(t, gitignore, ignored+"\n")
	}

	// The key is set, so CSRF protection is on from the first run - in
	// .env, never in the committed .env.example.
	env := readFile(t, root, ".env")
	assert.Regexp(t, regexp.MustCompile(`(?m)^APP_KEY=base64:\S+$`), env)
	assert.Contains(t, readFile(t, root, ".env.example"), "APP_KEY=\n")
	assert.Contains(t, env, "LOG_LEVEL=info\n")

	test := readFile(t, root, "tests/app_test.go")
	assert.Contains(t, test, `"example.com/shop/bootstrap"`)
	assert.Contains(t, test, "apptest.Boot(t, bootstrap.App)")
	assert.Contains(t, test, `Get("/up")`)
	_, err := parser.ParseFile(token.NewFileSet(), "app_test.go", test, parser.AllErrors)
	assert.NoError(t, err)

	agents := readFile(t, root, "AGENTS.md")
	assert.Contains(t, agents, "genesys make:")
	assert.Contains(t, agents, "apptest.Boot")
	assert.NotContains(t, agents, "registered in `migrations.go`")
	readme := readFile(t, root, "README.md")
	assert.Contains(t, readme, "genesys make:model")
	assert.NotContains(t, readme, "go run . key:generate")
}

// upgrade gives an existing project the files newer projects start with,
// and never touches one it already has.
func TestUpgradeAddsOnlyMissingScaffold(t *testing.T) {
	root := newProject(t)
	require.NoError(t, os.Remove(filepath.Join(root, "config", "cache.yaml")))
	require.NoError(t, os.Remove(filepath.Join(root, "config", "mail.yaml")))
	require.NoError(t, os.RemoveAll(filepath.Join(root, "database", "schema")))
	mine := filepath.Join(root, "config", "queue.yaml")
	require.NoError(t, os.WriteFile(mine, []byte("default: redis # mine\n"), 0o600))

	added, err := addMissingScaffold(root)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"config/cache.yaml", "config/mail.yaml", "database/schema/"}, added)

	assert.Contains(t, readFile(t, root, "config/mail.yaml"), "driver: ${MAIL_DRIVER:-log}")
	assert.Equal(t, "default: redis # mine\n", readFile(t, root, "config/queue.yaml"))
	assert.DirExists(t, filepath.Join(root, "database", "schema"))

	again, err := addMissingScaffold(root)
	require.NoError(t, err)
	assert.Empty(t, again)
}

// repoRoot is the framework checkout these tests run in.
func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	require.NoError(t, err)
	require.FileExists(t, filepath.Join(root, "go.mod"))
	return root
}

// offlineEnv builds against the module cache only, the way the vet tests
// resolve the framework from a temporary module.
func offlineEnv() []string {
	return append(os.Environ(), "GOFLAGS=-mod=mod", "GOPROXY=off", "GOWORK=off")
}

// The whole path a developer takes: `genesys new`, then every generator
// - several twice, which is where placeholder declarations collided -
// run by the genesys binary inside the project, then the project built
// against this checkout, migrated and its routes registered.
//
// The project's _test.go files (tests/app_test.go, and what make:test
// writes) import testutil/apptest; go build does not compile them, so
// they are parsed here rather than type-checked.
func TestScaffoldedProjectAndEveryGeneratorBuild(t *testing.T) {
	if testing.Short() {
		t.Skip("building a scaffolded project is slow")
	}
	root := repoRoot(t)
	bin := filepath.Join(t.TempDir(), "genesys")
	build := exec.Command("go", "build", "-o", bin, "./cmd/genesys")
	build.Dir = root
	output, err := build.CombinedOutput()
	require.NoError(t, err, "building genesys:\n%s", output)

	work := t.TempDir()
	run := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command(bin, args...)
		cmd.Dir = dir
		cmd.Env = offlineEnv()
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "genesys %s:\n%s", strings.Join(args, " "), out)
		return string(out)
	}
	run(work, "new", "shop", "--module", "example.com/shop")
	project := filepath.Join(work, "shop")

	goMod := readFile(t, project, "go.mod")
	goMod += "\nreplace github.com/genesysflow/go-genesys => " + root + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(project, "go.mod"), []byte(goMod), 0o600))
	sum, err := os.ReadFile(filepath.Join(root, "go.sum"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(project, "go.sum"), sum, 0o600))

	// Generators run from a subdirectory find the project above it.
	sub := filepath.Join(project, "app")
	for _, args := range [][]string{
		{"make:model", "Project", "-a"},
		{"make:model", "Task", "-mf", "-c", "--api"},
		{"make:migration", "add_due_on_to_tasks_table"},
		{"make:migration", "backfill_slugs"},
		{"make:policy", "TaskPolicy"},
		{"make:policy", "Billing"},
		{"make:resource", "Project"},
		{"make:resource", "TaskResource"},
		{"make:factory", "User", "--model=Project"},
		{"make:controller", "Dashboard"},
		{"make:middleware", "EnsureTeam"},
		{"make:provider", "Billing"},
		{"make:job", "SendInvoice"},
		{"make:job", "PruneStale"},
		{"make:event", "TaskCompleted"},
		{"make:listener", "NotifyOwner", "--event", "TaskCompleted"},
		{"make:listener", "Audit"},
		{"make:notification", "InvoicePaid"},
		{"make:notification", "TaskAssigned"},
		{"make:mail", "Welcome"},
		{"make:seeder", "Demo"},
		{"make:request", "StoreTask"},
		{"make:request", "UpdateTask"},
		{"make:command", "MonitorsAdd"},
		{"make:command", "reports:send"},
		{"make:enum", "TaskStatus", "--values=todo,in_progress,done"},
		{"make:enum", "Priority"},
		{"make:rule", "Uppercase"},
		{"make:observer", "Project"},
		{"make:cast", "Money"},
		{"make:scope", "Active"},
		{"make:channel", "Team"},
		{"make:exception", "PaymentFailed"},
		{"make:test", "LinksTest"},
		{"make:test", "Projects"},
		{"make:view", "projects.index"},
		{"make:component", "alert"},
		{"make:auth"},
	} {
		run(sub, args...)
	}

	// Made within the same second, the migrations still sort in the
	// order they were made.
	entries, err := os.ReadDir(filepath.Join(project, "database", "migrations"))
	require.NoError(t, err)
	var stamps []string
	for _, entry := range entries {
		if entry.Name() != "migrations.go" {
			stamps = append(stamps, entry.Name()[:len("2006_01_02_150405")])
		}
	}
	require.Len(t, stamps, 6)
	assert.True(t, slices.IsSorted(stamps) && len(slices.Compact(slices.Clone(stamps))) == len(stamps),
		"migration timestamps must be distinct and increasing: %v", stamps)

	// Every Go file is gofmt-clean, and every test file at least parses.
	require.NoError(t, filepath.WalkDir(project, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") {
			return err
		}
		content, err := os.ReadFile(path)
		require.NoError(t, err)
		formatted, err := format.Source(content)
		require.NoError(t, err, "%s does not parse", path)
		assert.Equal(t, string(formatted), string(content), "%s is not gofmt-clean", path)
		return nil
	}))

	goBuild := exec.Command("go", "build", "-o", filepath.Join(project, "shop"), ".")
	goBuild.Dir = project
	goBuild.Env = offlineEnv()
	output, err = goBuild.CombinedOutput()
	require.NoError(t, err, "the scaffolded project should build:\n%s", output)

	all := exec.Command("go", "build", "./...")
	all.Dir = project
	all.Env = offlineEnv()
	output, err = all.CombinedOutput()
	require.NoError(t, err, "every generated package should build:\n%s", output)

	// It migrates - dumping the schema without a warning - and boots its
	// routes, the make:auth wiring and the views' route names with them.
	app := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(filepath.Join(project, "shop"), args...)
		cmd.Dir = project
		var out bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &out
		require.NoError(t, cmd.Run(), "shop %s:\n%s", strings.Join(args, " "), out.String())
		return out.String()
	}
	migrated := app("migrate")
	assert.Contains(t, migrated, "create_users_table")
	assert.NotContains(t, migrated, "failed to dump schema")
	assert.NotContains(t, migrated, "CSRF protection is off")
	routes := app("route:list")
	for _, name := range []string{"login", "register", "password.request", "password.reset", "logout"} {
		assert.Regexp(t, regexp.MustCompile(`\s`+regexp.QuoteMeta(name)+`\n`), routes)
	}

	// genesys key:generate replaces the project's key from anywhere inside
	// it, without booting the application - so without the CSRF warning a
	// keyless application prints at boot.
	appKey := regexp.MustCompile(`(?m)^APP_KEY=(\S+)$`)
	before := appKey.FindStringSubmatch(readFile(t, project, ".env"))
	require.Len(t, before, 2)
	keyed := run(sub, "key:generate")
	assert.NotContains(t, keyed, "CSRF protection is off")
	after := appKey.FindStringSubmatch(readFile(t, project, ".env"))
	require.Len(t, after, 2)
	assert.NotEqual(t, before[1], after[1], "the project's APP_KEY should be replaced")
	assert.NoFileExists(t, filepath.Join(sub, ".env"))

	// A generator that fails says why, once, and exits non-zero.
	fail := exec.Command(bin, "make:resource", "Missing")
	fail.Dir = project
	fail.Env = offlineEnv()
	out, err := fail.CombinedOutput()
	require.Error(t, err)
	assert.Equal(t, 1, strings.Count(string(out), "has no model Missing"), "the error is printed once:\n%s", out)
}
