package commands_test

import (
	"fmt"
	"go/format"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/genesysflow/go-genesys/console/cli"
	"github.com/genesysflow/go-genesys/console/commands"
	"github.com/genesysflow/go-genesys/contracts"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// goGenerators are the make:* commands that emit Go, with the directory
// each writes into. A stub that does not compile is worse than no stub:
// the developer's first act is to debug the framework's own output.
var goGenerators = []struct {
	name string
	dir  string
	make func(contracts.Application) *cli.Command
}{
	{"make:mail", "app/mail", commands.MakeMailCommand},
	{"make:notification", "app/notifications", commands.MakeNotificationCommand},
	{"make:factory", "database/factories", commands.MakeFactoryCommand},
	{"make:resource", "app/resources", commands.MakeResourceCommand},
	{"make:rule", "app/rules", commands.MakeRuleCommand},
	{"make:observer", "app/observers", commands.MakeObserverCommand},
	{"make:cast", "app/casts", commands.MakeCastCommand},
	{"make:scope", "app/scopes", commands.MakeScopeCommand},
	{"make:channel", "app/broadcasting", commands.MakeChannelCommand},
	{"make:exception", "app/exceptions", commands.MakeExceptionCommand},
	{"make:enum", "app/enums", commands.MakeEnumCommand},
	{"make:policy", "app/policies", commands.MakePolicyCommand},
}

// cobraGenerators are the make:* commands still built directly on cobra.
// They were only ever parsed, never compiled, which is how a listener
// stub naming a type that does not exist went unnoticed.
var cobraGenerators = []struct {
	name string
	args []string
	dir  string
	make func(contracts.Application) *cobra.Command
}{
	{"make:job", nil, "app/jobs", commands.MakeJobCommand},
	{"make:event", nil, "app/events", commands.MakeEventCommand},
	{"make:listener", nil, "app/listeners", commands.MakeListenerCommand},
	{"make:seeder", nil, "database/seeders", commands.MakeSeederCommand},
	{"make:request", nil, "app/requests", commands.MakeRequestCommand},
	{"make:command", nil, "app/console", commands.MakeCommandCommand},
	{"make:controller", nil, "app/controllers", commands.MakeControllerCommand},
	{"make:controller --resource", []string{"--resource"}, "app/controllers", commands.MakeControllerCommand},
	{"make:model", nil, "app/models", commands.MakeModelCommand},
	{"make:middleware", nil, "app/middleware", commands.MakeMiddlewareCommand},
	{"make:provider", nil, "app/providers", commands.MakeProviderCommand},
	{"make:migration", nil, "database/migrations", commands.MakeMigrationCommand},
}

// copyStubs copies what a generator wrote into its own package directory
// in the build workspace. One directory per generator: the stubs declare
// different package names and cannot share a directory.
func copyStubs(t *testing.T, name, source, target string) {
	t.Helper()
	entries, err := os.ReadDir(source)
	require.NoError(t, err, "%s wrote nothing into %s", name, source)
	require.NoError(t, os.MkdirAll(target, 0o755))
	for _, entry := range entries {
		content, err := os.ReadFile(filepath.Join(source, entry.Name()))
		require.NoError(t, err)

		// gofmt-clean as written, so a project's formatting check passes
		// on code nobody has edited yet.
		formatted, err := format.Source(content)
		require.NoError(t, err, "%s wrote invalid Go", name)
		assert.Equal(t, string(formatted), string(content), "%s output should be gofmt-clean", name)

		require.NoError(t, os.WriteFile(filepath.Join(target, entry.Name()), content, 0o600))
	}
}

// Every Go stub a generator writes is compiled against the framework.
// Each goes into its own package directory, since they declare different
// package names and would otherwise collide.
func TestEveryGeneratorProducesCompilingCode(t *testing.T) {
	if testing.Short() {
		t.Skip("compiling every stub is slow")
	}

	root := repoRoot(t)
	workspace := filepath.Join(root, "console", "commands", "genstubs")
	require.NoError(t, os.MkdirAll(workspace, 0o755))
	t.Cleanup(func() { _ = os.RemoveAll(workspace) })

	for _, generator := range goGenerators {
		app := generatorApp(t)

		_, err := runCommand(t, app, generator.make(app), "Sample")
		require.NoError(t, err, "%s should generate", generator.name)

		copyStubs(t, generator.name,
			filepath.Join(app.BasePath(), filepath.FromSlash(generator.dir)),
			filepath.Join(workspace, filepath.Base(generator.dir)))
	}

	for i, generator := range cobraGenerators {
		app := generatorApp(t)

		// make:migration registers what it creates in bootstrap/app.go.
		bootstrap := filepath.Join(app.BasePath(), "bootstrap")
		require.NoError(t, os.MkdirAll(bootstrap, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(bootstrap, "app.go"),
			[]byte("package bootstrap\n\n// DO NOT DELETE: Add new migrations here\n"), 0o600))

		command := generator.make(app)
		command.SetArgs(append([]string{"Sample"}, generator.args...))
		command.SetOut(io.Discard)
		require.NoError(t, command.Execute(), "%s should generate", generator.name)

		copyStubs(t, generator.name,
			filepath.Join(app.BasePath(), filepath.FromSlash(generator.dir)),
			filepath.Join(workspace, fmt.Sprintf("cobra%d_%s", i, filepath.Base(generator.dir))))
	}

	build := exec.Command("go", "build", "./console/commands/genstubs/...")
	build.Dir = root
	output, err := build.CombinedOutput()
	assert.NoError(t, err, "every generated stub should compile:\n%s", output)
}
