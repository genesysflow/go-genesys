package commands

import (
	"fmt"
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/genesysflow/go-genesys/contracts"
	"github.com/genesysflow/go-genesys/support"
	"github.com/spf13/cobra"
	"golang.org/x/mod/modfile"
)

// generatorSpec describes a simple template-driven make:* generator.
type generatorSpec struct {
	use      string
	short    string
	long     string
	template string
	dir      string
	suffix   string // appended to the type name when missing (e.g. "Seeder")
}

func makeGeneratorCommand(root projectRoot, spec generatorSpec) *cobra.Command {
	return &cobra.Command{
		Use:          spec.use,
		Short:        spec.short,
		Long:         spec.long,
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			base, err := root()
			if err != nil {
				return err
			}
			name := generatorName(args[0], spec.suffix)
			return writeStub(cmd.OutOrStdout(), base, spec.dir, name, spec.template, map[string]any{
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
func writeStub(out io.Writer, base, dir, name, template string, data map[string]any) error {
	if !identifier.MatchString(name) {
		return fmt.Errorf("%q is not a usable name", name)
	}
	path := filepath.Join(base, filepath.FromSlash(dir), support.ToSnakeCase(name)+".go")

	content, err := render(template, data)
	if err != nil {
		return err
	}
	if err := writeGenerated(path, content); err != nil {
		return err
	}
	fmt.Fprintf(out, "✓ Created: %s\n", relativeToBase(base, path))
	return nil
}

// appModule reads the application's module path from its go.mod, for a
// stub that imports one of the application's own packages. It uses the
// go command's own parser, so any valid go.mod is read correctly - a
// comment after the path, a tab, a quoted path.
func appModule(basePath string) (string, error) {
	path := filepath.Join(basePath, "go.mod")
	goMod, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	module := modfile.ModulePath(goMod)
	if module == "" {
		return "", fmt.Errorf("no module directive in %s", path)
	}
	return module, nil
}

// resolveEvent finds the event type a listener is asked to handle among
// the exported types declared in app/events, so a typo is reported
// rather than written into a listener that will not compile. The name
// is matched as given, then in PascalCase, then ignoring case - which
// finds an OTPRequested asked for as otp_requested.
//
// Only types the listener can name are candidates: those in files the
// current build includes (build tags and GOOS/GOARCH suffixes apply),
// and not generic ones, which the listener would have to instantiate.
func resolveEvent(basePath, name string) (string, error) {
	dir := filepath.Join(basePath, "app", "events")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", fmt.Errorf("no app/events package to find %s in: create the event with make:event %s", name, name)
	}

	var types []string
	for _, entry := range entries {
		file := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(file, ".go") || strings.HasSuffix(file, "_test.go") {
			continue
		}
		if built, err := build.Default.MatchFile(dir, file); err != nil || !built {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, file), nil, parser.SkipObjectResolution)
		if err != nil {
			return "", fmt.Errorf("reading app/events: %w", err)
		}
		for _, decl := range parsed.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.TYPE {
				continue
			}
			for _, spec := range gen.Specs {
				if typeSpec := spec.(*ast.TypeSpec); typeSpec.Name.IsExported() && typeSpec.TypeParams == nil {
					types = append(types, typeSpec.Name.Name)
				}
			}
		}
	}

	pascal := support.ToPascalCase(name)
	for _, candidate := range []string{name, pascal} {
		if slices.Contains(types, candidate) {
			return candidate, nil
		}
	}
	for _, typ := range types {
		if strings.EqualFold(typ, pascal) {
			return typ, nil
		}
	}

	slices.Sort(types)
	known := "none yet"
	if len(types) > 0 {
		known = strings.Join(types, ", ")
	}
	return "", fmt.Errorf("app/events has no event %s (it has: %s); create it with make:event %s", name, known, pascal)
}

// MakeJobCommand creates the make:job command. The type takes the name
// as given, as Laravel's does: make:job SendInvoice writes SendInvoice.
func MakeJobCommand(app contracts.Application) *cobra.Command {
	return makeJobCommand(appRoot(app))
}

func makeJobCommand(root projectRoot) *cobra.Command {
	return makeGeneratorCommand(root, generatorSpec{
		use: "make:job <name>", short: "Create a new queueable job",
		template: "job.go.tmpl", dir: "app/jobs",
	})
}

// MakeEventCommand creates the make:event command.
func MakeEventCommand(app contracts.Application) *cobra.Command {
	return makeEventCommand(appRoot(app))
}

func makeEventCommand(root projectRoot) *cobra.Command {
	return makeGeneratorCommand(root, generatorSpec{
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
	return makeListenerCommand(appRoot(app))
}

func makeListenerCommand(root projectRoot) *cobra.Command {
	var event string
	cmd := &cobra.Command{
		Use:   "make:listener <name>",
		Short: "Create a new event listener",
		Example: `  make:listener SendShipmentNotification
  make:listener SendShipmentNotification --event OrderShipped`,
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			base, err := root()
			if err != nil {
				return err
			}
			name := generatorName(args[0], "")
			data := map[string]any{
				"Name":      name,
				"LowerName": support.ToSnakeCase(name),
			}
			if event != "" {
				module, err := appModule(base)
				if err != nil {
					return fmt.Errorf("make:listener --event imports app/events, so it needs the application's module path: %w", err)
				}
				resolved, err := resolveEvent(base, event)
				if err != nil {
					return err
				}
				data["Event"] = resolved
				data["EventsImport"] = module + "/app/events"
			}
			return writeStub(cmd.OutOrStdout(), base, "app/listeners", name, "listener.go.tmpl", data)
		},
	}
	cmd.Flags().StringVarP(&event, "event", "e", "", "the event it handles, a type in app/events")
	return cmd
}

// MakeSeederCommand creates the make:seeder command.
func MakeSeederCommand(app contracts.Application) *cobra.Command {
	return makeSeederCommand(appRoot(app))
}

func makeSeederCommand(root projectRoot) *cobra.Command {
	return makeGeneratorCommand(root, generatorSpec{
		use: "make:seeder <name>", short: "Create a new database seeder",
		template: "seeder.go.tmpl", dir: "database/seeders", suffix: "Seeder",
	})
}

// MakeRequestCommand creates the make:request command.
func MakeRequestCommand(app contracts.Application) *cobra.Command {
	return makeRequestCommand(appRoot(app))
}

func makeRequestCommand(root projectRoot) *cobra.Command {
	return makeGeneratorCommand(root, generatorSpec{
		use: "make:request <name>", short: "Create a new form request",
		template: "request.go.tmpl", dir: "app/requests", suffix: "Request",
	})
}

// commandName is what a console command may be called: lower case,
// namespaced with colons, words joined with dashes.
var commandName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*(:[a-z0-9][a-z0-9_-]*)*$`)

// consoleCommandName derives a command's name from the type name it was
// generated under: MonitorsAdd -> monitors:add, SendDailyReport ->
// send:daily-report. The first word is the namespace, as in Laravel's
// queue:work and make:model.
func consoleCommandName(name string) string {
	words := strings.Split(support.ToSnakeCase(name), "_")
	if len(words) == 1 {
		return words[0]
	}
	return words[0] + ":" + strings.Join(words[1:], "-")
}

// MakeCommandCommand creates the make:command command.
func MakeCommandCommand(app contracts.Application) *cobra.Command {
	return makeCommandCommand(appRoot(app))
}

func makeCommandCommand(root projectRoot) *cobra.Command {
	var command string
	cmd := &cobra.Command{
		Use:   "make:command <name>",
		Short: "Create a new console command",
		Long: `Create a console command in app/console, built on cli.Command and
registered with WithCommands. The command's name comes from the type's -
MonitorsAdd is monitors:add - or from the argument when it is already
one, or from --command.`,
		Example: `  make:command MonitorsAdd
  make:command monitors:add
  make:command PruneStale --command=monitors:prune`,
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			base, err := root()
			if err != nil {
				return err
			}
			arg := args[0]
			name := command
			if strings.Contains(arg, ":") {
				if name == "" {
					name = arg
				}
				arg = strings.NewReplacer(":", "_", "-", "_").Replace(arg)
			}
			typeName := strings.TrimSuffix(support.ToPascalCase(arg), "Command")
			if name == "" {
				name = consoleCommandName(typeName)
			}
			if !commandName.MatchString(name) {
				return fmt.Errorf("make:command: %q is not a usable command name: use lower case, colons and dashes, as in monitors:add", name)
			}
			return writeStub(cmd.OutOrStdout(), base, "app/console", typeName, "command.go.tmpl", map[string]any{
				"Name":      typeName,
				"LowerName": support.ToSnakeCase(typeName),
				"Command":   name,
			})
		},
	}
	cmd.Flags().StringVar(&command, "command", "", "the command's name, e.g. monitors:add")
	return cmd
}
