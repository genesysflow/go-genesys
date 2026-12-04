package commands

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/genesysflow/go-genesys/console/cli"
	"github.com/genesysflow/go-genesys/contracts"
	"github.com/genesysflow/go-genesys/support"
)

// fileGenerator describes a make:* command that renders one stub.
type fileGenerator struct {
	name        string // command name, e.g. "make:mail"
	description string
	long        string
	template    string
	dir         string // relative to the application root
	suffix      string // appended to the type name when missing
	trimSuffix  string // removed from the type name, e.g. "Test" for make:test
	fileSuffix  string // appended to the file name, e.g. "_test"
	ext         string // file extension, ".go" by default
	options     []cli.Option

	// prepare adds what the template needs beyond the name, from the
	// options the command was given. It runs before anything is written,
	// so an error leaves no file behind.
	prepare func(base, name string, options map[string]string, data map[string]any) error
}

// makeFileCommand builds the command for a generator spec.
func makeFileCommand(root projectRoot, spec fileGenerator) *cli.Command {
	return &cli.Command{
		Name:        spec.name,
		Description: spec.description,
		Long:        spec.long,
		Arguments: []cli.Argument{
			{Name: "name", Description: "The name of the generated type", Required: true},
		},
		Options: spec.options,
		Handle: func(c *cli.Context) error {
			base, err := root()
			if err != nil {
				return err
			}
			options := map[string]string{}
			for _, option := range spec.options {
				options[option.Name] = c.Option(option.Name)
			}
			_, err = generateFile(c.Cobra().OutOrStdout(), base, spec, c.Argument("name"), options)
			return err
		},
	}
}

// generateFile renders a generator's stub for the named type into the
// project at base, returning the file it wrote.
func generateFile(out io.Writer, base string, spec fileGenerator, arg string, options map[string]string) (string, error) {
	name := support.ToPascalCase(arg)
	if spec.trimSuffix != "" && name != spec.trimSuffix {
		name = strings.TrimSuffix(name, spec.trimSuffix)
	}
	if name == "" {
		return "", fmt.Errorf("%s: a name is required", spec.name)
	}
	if spec.suffix != "" && !strings.HasSuffix(name, spec.suffix) {
		name += spec.suffix
	}
	if !identifier.MatchString(name) {
		return "", fmt.Errorf("%s: %q is not a usable type name", spec.name, arg)
	}

	ext := spec.ext
	if ext == "" {
		ext = ".go"
	}

	data := map[string]any{
		"Name":      name,
		"LowerName": support.ToSnakeCase(name),
	}
	if spec.prepare != nil {
		if err := spec.prepare(base, name, options, data); err != nil {
			return "", fmt.Errorf("%s: %w", spec.name, err)
		}
	}

	content, err := render(spec.template, data)
	if err != nil {
		return "", err
	}

	path := filepath.Join(base, filepath.FromSlash(spec.dir), support.ToSnakeCase(name)+spec.fileSuffix+ext)
	if err := writeGenerated(path, content); err != nil {
		return "", fmt.Errorf("%s: %w", spec.name, err)
	}

	fmt.Fprintln(out, "✓ Created: "+relativeToBase(base, path))
	return path, nil
}

// writeGenerated creates the parent directory and writes content, never
// replacing an existing file: a generator that overwrites is a generator
// that eats work in progress.
func writeGenerated(path string, content []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return fmt.Errorf("creating %s: %w", filepath.Dir(path), err)
	}
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("file already exists: %s", path)
	}
	return os.WriteFile(path, content, 0o600)
}

// relativeToBase renders a path for display, relative to the app root.
func relativeToBase(base, path string) string {
	if rel, err := filepath.Rel(base, path); err == nil {
		return filepath.ToSlash(rel)
	}
	return path
}

// modelOption is the --model flag of the generators that act on a model.
var modelOption = cli.Option{
	Name:        "model",
	Description: "the model it acts on, a type in app/models (default: its own name without the suffix)",
	TakesValue:  true,
}

// withModel resolves the generator's model and the import it needs. A
// model that cannot be found is an error when required, and otherwise
// leaves the template to write its model-less form.
func withModel(suffix string, required bool) func(base, name string, options map[string]string, data map[string]any) error {
	return func(base, name string, options map[string]string, data map[string]any) error {
		model, ok, err := modelFor(base, options["model"], name, suffix)
		if err != nil {
			return err
		}
		if !ok {
			if !required {
				return nil
			}
			guess := strings.TrimSuffix(name, suffix)
			if _, err := findModel(base, guess); err != nil {
				return fmt.Errorf("%w, or pass --model", err)
			}
		}
		module, err := appModule(base)
		if err != nil {
			return fmt.Errorf("it imports app/models, so it needs the application's module path: %w", err)
		}
		data["Model"] = model.Name
		data["Module"] = module
		data["EmbedsModel"] = model.EmbedsModel
		data["Fields"] = model.Fields
		return nil
	}
}

var makeMailSpec = fileGenerator{
	name: "make:mail", description: "Create a new mailable",
	template: "mail.go.tmpl", dir: "app/mail", suffix: "Mail",
}

// MakeMailCommand creates the make:mail command.
func MakeMailCommand(app contracts.Application) *cli.Command {
	return makeMailCommand(appRoot(app))
}

func makeMailCommand(root projectRoot) *cli.Command { return makeFileCommand(root, makeMailSpec) }

// MakeNotificationCommand creates the make:notification command. The
// type takes the name as given, as Laravel's does: make:notification
// InvoicePaid writes InvoicePaid.
func MakeNotificationCommand(app contracts.Application) *cli.Command {
	return makeNotificationCommand(appRoot(app))
}

func makeNotificationCommand(root projectRoot) *cli.Command {
	return makeFileCommand(root, fileGenerator{
		name: "make:notification", description: "Create a new notification",
		template: "notification.go.tmpl", dir: "app/notifications",
	})
}

// factoryFields are the model fields a factory fills on its own, by
// name, with the faker call that suits them. Only plain string fields
// the model declares are filled.
var factoryFields = []struct{ field, expr string }{
	{"Name", "fake.Name()"},
	{"Username", "fake.Username()"},
	{"Email", "fake.Email()"},
	{"Title", "fake.Sentence(4)"},
	{"Slug", "fake.Slug(3)"},
	{"Body", "fake.Paragraph(3)"},
	{"Content", "fake.Paragraph(3)"},
	{"Description", "fake.Sentence(12)"},
	{"Phone", "fake.Phone()"},
	{"URL", "fake.URL()"},
}

var makeFactorySpec = fileGenerator{
	name: "make:factory", description: "Create a new model factory",
	long: `Create a factory for a model in app/models: --model, or the
factory's name without "Factory" (UserFactory -> models.User).`,
	template: "factory.go.tmpl", dir: "database/factories", suffix: "Factory",
	options: []cli.Option{modelOption},
	prepare: func(base, name string, options map[string]string, data map[string]any) error {
		if err := withModel("Factory", true)(base, name, options, data); err != nil {
			return err
		}
		fields := data["Fields"].(map[string]string)
		var fill [][2]string
		for _, candidate := range factoryFields {
			if fields[candidate.field] == "string" {
				fill = append(fill, [2]string{candidate.field, candidate.expr})
			}
		}
		data["Fill"] = fill
		return nil
	},
}

// MakeFactoryCommand creates the make:factory command.
func MakeFactoryCommand(app contracts.Application) *cli.Command {
	return makeFactoryCommand(appRoot(app))
}

func makeFactoryCommand(root projectRoot) *cli.Command { return makeFileCommand(root, makeFactorySpec) }

// MakeResourceCommand creates the make:resource command.
func MakeResourceCommand(app contracts.Application) *cli.Command {
	return makeResourceCommand(appRoot(app))
}

func makeResourceCommand(root projectRoot) *cli.Command {
	return makeFileCommand(root, fileGenerator{
		name: "make:resource", description: "Create a new API resource",
		long: `Create a JSON resource for a model in app/models: --model, or the
resource's name without "Resource" (UserResource -> models.User).`,
		template: "resource.go.tmpl", dir: "app/resources", suffix: "Resource",
		options: []cli.Option{modelOption},
		prepare: withModel("Resource", true),
	})
}

// MakeRuleCommand creates the make:rule command.
func MakeRuleCommand(app contracts.Application) *cli.Command {
	return makeRuleCommand(appRoot(app))
}

func makeRuleCommand(root projectRoot) *cli.Command {
	return makeFileCommand(root, fileGenerator{
		name: "make:rule", description: "Create a new validation rule",
		template: "rule.go.tmpl", dir: "app/rules", suffix: "Rule",
	})
}

// MakeObserverCommand creates the make:observer command.
func MakeObserverCommand(app contracts.Application) *cli.Command {
	return makeObserverCommand(appRoot(app))
}

func makeObserverCommand(root projectRoot) *cli.Command {
	return makeFileCommand(root, fileGenerator{
		name: "make:observer", description: "Create a new model observer",
		template: "observer.go.tmpl", dir: "app/observers", suffix: "Observer",
	})
}

// MakeCastCommand creates the make:cast command.
func MakeCastCommand(app contracts.Application) *cli.Command {
	return makeCastCommand(appRoot(app))
}

func makeCastCommand(root projectRoot) *cli.Command {
	return makeFileCommand(root, fileGenerator{
		name: "make:cast", description: "Create a new attribute cast",
		template: "cast.go.tmpl", dir: "app/casts", suffix: "Cast",
	})
}

// MakeScopeCommand creates the make:scope command.
func MakeScopeCommand(app contracts.Application) *cli.Command {
	return makeScopeCommand(appRoot(app))
}

func makeScopeCommand(root projectRoot) *cli.Command {
	return makeFileCommand(root, fileGenerator{
		name: "make:scope", description: "Create a new query scope",
		template: "scope.go.tmpl", dir: "app/scopes", suffix: "Scope",
	})
}

// MakeChannelCommand creates the make:channel command.
func MakeChannelCommand(app contracts.Application) *cli.Command {
	return makeChannelCommand(appRoot(app))
}

func makeChannelCommand(root projectRoot) *cli.Command {
	return makeFileCommand(root, fileGenerator{
		name: "make:channel", description: "Create a new broadcast channel authorizer",
		template: "channel.go.tmpl", dir: "app/broadcasting", suffix: "Channel",
	})
}

// MakeExceptionCommand creates the make:exception command.
func MakeExceptionCommand(app contracts.Application) *cli.Command {
	return makeExceptionCommand(appRoot(app))
}

func makeExceptionCommand(root projectRoot) *cli.Command {
	return makeFileCommand(root, fileGenerator{
		name: "make:exception", description: "Create a new application error type",
		template: "exception.go.tmpl", dir: "app/exceptions", suffix: "Exception",
	})
}

// enumValue is what an enum value may be: it is written into a Go string
// literal and becomes part of a constant's name.
var enumValue = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_\-. ]*$`)

// MakeEnumCommand creates the make:enum command.
func MakeEnumCommand(app contracts.Application) *cli.Command {
	return makeEnumCommand(appRoot(app))
}

func makeEnumCommand(root projectRoot) *cli.Command {
	return makeFileCommand(root, fileGenerator{
		name: "make:enum", description: "Create a new enum type",
		long: `Create a string enum in app/enums, with a constant for each of --values.

A string enum is stored in a string column as its value, and validated
with rule.In(enums.StatusValues()...).`,
		template: "enum.go.tmpl", dir: "app/enums",
		options: []cli.Option{{
			Name: "values", TakesValue: true,
			Description: `the values it may take, comma-separated: --values=todo,in_progress,done`,
		}},
		prepare: func(base, name string, options map[string]string, data map[string]any) error {
			var values [][2]string
			seen := map[string]bool{}
			for _, raw := range strings.Split(options["values"], ",") {
				value := strings.TrimSpace(raw)
				if value == "" {
					continue
				}
				if !enumValue.MatchString(value) {
					return fmt.Errorf("--values: %q is not a usable value: use letters, digits, '_', '-', '.' and spaces", value)
				}
				constant := name + support.ToPascalCase(strings.NewReplacer(".", "_").Replace(value))
				if !identifier.MatchString(constant) || seen[constant] {
					return fmt.Errorf("--values: %q does not make a distinct constant name", value)
				}
				seen[constant] = true
				values = append(values, [2]string{constant, value})
			}
			data["Values"] = values
			return nil
		},
	})
}

// MakeTestCommand creates the make:test command: tests/<name>_test.go,
// booting the application with apptest. A "Test" suffix on the name is
// dropped, so make:test LinksTest writes TestLinks in links_test.go.
func MakeTestCommand(app contracts.Application) *cli.Command {
	return makeTestCommand(appRoot(app))
}

func makeTestCommand(root projectRoot) *cli.Command {
	return makeFileCommand(root, fileGenerator{
		name: "make:test", description: "Create a new test",
		template: "test.go.tmpl", dir: "tests", trimSuffix: "Test", fileSuffix: "_test",
		prepare: func(base, name string, options map[string]string, data map[string]any) error {
			module, err := appModule(base)
			if err != nil {
				return fmt.Errorf("the test boots bootstrap.App, so it needs the application's module path: %w", err)
			}
			data["Module"] = module
			return nil
		},
	})
}

// MakeViewCommand creates the make:view command, writing a template at
// the dot-notation name the view layer resolves ("users.index").
func MakeViewCommand(app contracts.Application) *cli.Command {
	return makeViewCommand(appRoot(app))
}

func makeViewCommand(root projectRoot) *cli.Command {
	return makeViewFileCommand(root, "make:view", "Create a new view", "view.html.tmpl", "resources/views")
}

// MakeComponentCommand creates the make:component command.
func MakeComponentCommand(app contracts.Application) *cli.Command {
	return makeComponentCommand(appRoot(app))
}

func makeComponentCommand(root projectRoot) *cli.Command {
	return makeViewFileCommand(root, "make:component", "Create a new view component", "component.html.tmpl", "resources/views/components")
}

// makeViewFileCommand builds a generator that writes an HTML template
// under a views directory, addressed in dot notation.
func makeViewFileCommand(root projectRoot, name, description, templateName, dir string) *cli.Command {
	return &cli.Command{
		Name:        name,
		Description: description,
		Arguments: []cli.Argument{
			{Name: "name", Description: `The view name in dot notation, e.g. "users.index"`, Required: true},
		},
		Handle: func(c *cli.Context) error {
			base, err := root()
			if err != nil {
				return err
			}
			viewName := c.Argument("name")

			relative, err := viewPath(viewName)
			if err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}

			content, err := render(templateName, map[string]string{
				"Name":      viewName,
				"LowerName": strings.ToLower(viewName),
			})
			if err != nil {
				return err
			}

			path := filepath.Join(base, filepath.FromSlash(dir), relative)
			if err := writeGenerated(path, content); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}

			fmt.Fprintln(c.Cobra().OutOrStdout(), "✓ Created: "+relativeToBase(base, path))
			return nil
		},
	}
}

// viewPath turns "users.index" into "users/index.html", refusing any
// name that would escape the views directory.
func viewPath(name string) (string, error) {
	if name == "" {
		return "", fmt.Errorf("a view name is required")
	}

	segments := strings.Split(name, ".")
	for _, segment := range segments {
		if segment == "" || segment == "." || segment == ".." ||
			strings.ContainsAny(segment, `/\`) {
			return "", fmt.Errorf("invalid view name %q", name)
		}
	}

	return filepath.Join(append(segments[:len(segments)-1:len(segments)-1], segments[len(segments)-1]+".html")...), nil
}

var makePolicySpec = fileGenerator{
	name: "make:policy", description: "Create a new authorization policy",
	long: `Create a policy for a model in app/models: --model, or the policy's
name without "Policy" (ProjectPolicy -> models.Project). Without a model
it writes only the abilities that act on no instance.`,
	template: "policy.go.tmpl", dir: "app/policies", suffix: "Policy",
	options: []cli.Option{modelOption},
	prepare: func(base, name string, options map[string]string, data map[string]any) error {
		if err := withModel("Policy", false)(base, name, options, data); err != nil {
			return err
		}
		// Ownership is checked only against a field the model is known
		// to declare, with the type the comparison needs.
		if fields, ok := data["Fields"].(map[string]string); ok {
			for _, owner := range []string{"UserID", "OwnerID", "AuthorID"} {
				if fields[owner] == "int64" {
					data["Owner"] = owner
					break
				}
			}
		}
		return nil
	},
}

// MakePolicyCommand creates the make:policy command.
func MakePolicyCommand(app contracts.Application) *cli.Command {
	return makePolicyCommand(appRoot(app))
}

func makePolicyCommand(root projectRoot) *cli.Command { return makeFileCommand(root, makePolicySpec) }
