package commands

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/genesysflow/go-genesys/contracts"
	"github.com/genesysflow/go-genesys/support"
	"github.com/spf13/cobra"
)

// generatorSpec describes a simple template-driven make:* generator.
type generatorSpec struct {
	use      string
	short    string
	template string
	dir      string
	suffix   string // appended to the type name when missing (e.g. "Seeder")
}

func makeGeneratorCommand(app contracts.Application, spec generatorSpec) *cobra.Command {
	return &cobra.Command{
		Use:   spec.use,
		Short: spec.short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := generatorName(args[0], spec.suffix)
			return writeStub(app, spec.dir, name, spec.template, map[string]string{
				"Name":      name,
				"LowerName": support.ToSnakeCase(name),
			})
		},
	}
}

// generatorName turns a command argument into the generated type's name.
func generatorName(arg, suffix string) string {
	name := support.ToPascalCase(arg)
	if suffix != "" && !strings.HasSuffix(name, suffix) {
		name += suffix
	}
	return name
}

// writeStub renders a template into dir/<snake_name>.go, refusing to
// overwrite a file that is already there.
func writeStub(app contracts.Application, dir, name, template string, data map[string]string) error {
	target := filepath.Join(app.BasePath(), filepath.FromSlash(dir))
	if err := os.MkdirAll(target, 0o755); err != nil {
		return fmt.Errorf("failed to create directory: %w", err)
	}

	path := filepath.Join(target, support.ToSnakeCase(name)+".go")
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("file already exists: %s", path)
	}

	content, err := render(template, data)
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		return err
	}
	fmt.Printf("✓ Created: %s\n", path)
	return nil
}

// appModule reads the application's module path from its go.mod, for a
// stub that imports one of the application's own packages.
func appModule(basePath string) (string, error) {
	goMod, err := os.ReadFile(filepath.Join(basePath, "go.mod"))
	if err != nil {
		return "", err
	}
	for line := range strings.Lines(string(goMod)) {
		if module, ok := strings.CutPrefix(strings.TrimSpace(line), "module "); ok {
			return strings.Trim(strings.TrimSpace(module), `"`), nil
		}
	}
	return "", fmt.Errorf("no module directive in %s", filepath.Join(basePath, "go.mod"))
}

// MakeJobCommand creates the make:job command.
func MakeJobCommand(app contracts.Application) *cobra.Command {
	return makeGeneratorCommand(app, generatorSpec{
		use: "make:job <name>", short: "Create a new queueable job",
		template: "job.go.tmpl", dir: "app/jobs", suffix: "Job",
	})
}

// MakeEventCommand creates the make:event command.
func MakeEventCommand(app contracts.Application) *cobra.Command {
	return makeGeneratorCommand(app, generatorSpec{
		use: "make:event <name>", short: "Create a new event",
		template: "event.go.tmpl", dir: "app/events",
	})
}

// MakeListenerCommand creates the make:listener command.
//
// With --event the listener takes that event, one of app/events, as its
// own type. Without it the listener takes any event: a stub naming an
// event type that does not exist would leave the application unable to
// build until someone edited it.
func MakeListenerCommand(app contracts.Application) *cobra.Command {
	var event string
	cmd := &cobra.Command{
		Use:   "make:listener <name>",
		Short: "Create a new event listener",
		Example: `  make:listener SendShipmentNotification
  make:listener SendShipmentNotification --event OrderShipped`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := generatorName(args[0], "")
			data := map[string]string{
				"Name":      name,
				"LowerName": support.ToSnakeCase(name),
			}
			if event != "" {
				module, err := appModule(app.BasePath())
				if err != nil {
					return fmt.Errorf("make:listener --event imports app/events, so it needs the application's module path: %w", err)
				}
				data["Event"] = support.ToPascalCase(event)
				data["EventsImport"] = module + "/app/events"
			}
			return writeStub(app, "app/listeners", name, "listener.go.tmpl", data)
		},
	}
	cmd.Flags().StringVarP(&event, "event", "e", "", "the event it handles, a type in app/events")
	return cmd
}

// MakeSeederCommand creates the make:seeder command.
func MakeSeederCommand(app contracts.Application) *cobra.Command {
	return makeGeneratorCommand(app, generatorSpec{
		use: "make:seeder <name>", short: "Create a new database seeder",
		template: "seeder.go.tmpl", dir: "database/seeders", suffix: "Seeder",
	})
}

// MakeRequestCommand creates the make:request command.
func MakeRequestCommand(app contracts.Application) *cobra.Command {
	return makeGeneratorCommand(app, generatorSpec{
		use: "make:request <name>", short: "Create a new form request",
		template: "request.go.tmpl", dir: "app/requests", suffix: "Request",
	})
}

// MakeCommandCommand creates the make:command command.
func MakeCommandCommand(app contracts.Application) *cobra.Command {
	return makeGeneratorCommand(app, generatorSpec{
		use: "make:command <name>", short: "Create a new console command",
		template: "command.go.tmpl", dir: "app/console",
	})
}
