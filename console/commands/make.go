package commands

import (
	"bytes"
	"fmt"
	"go/format"
	"go/token"
	"go/types"
	"io"
	"path/filepath"
	"strings"
	"text/template"

	"github.com/genesysflow/go-genesys/contracts"
	"github.com/genesysflow/go-genesys/database/modelgen"
	"github.com/genesysflow/go-genesys/support"
	"github.com/genesysflow/go-genesys/templates"
	"github.com/spf13/cobra"
)

// MakeControllerCommand creates the make:controller command.
func MakeControllerCommand(app contracts.Application) *cobra.Command {
	return makeControllerCommand(appRoot(app))
}

func makeControllerCommand(root projectRoot) *cobra.Command {
	var options controllerOptions
	cmd := &cobra.Command{
		Use:   "make:controller <name>",
		Short: "Create a new controller",
		Long: `Create a new controller in app/controllers.

-r writes a resource controller for a model's HTML pages - index, create,
store, show, edit, update and destroy - loading the model with
http.BindModel and validating with http.ValidateRequest. --api writes the
JSON variant, without the two form pages. The model is --model, or the
controller's name without "Controller" (PostController -> models.Post).`,
		Example: `  make:controller DashboardController
  make:controller PostController -r
  make:controller Api/PostController --api --model=Post`,
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			base, err := root()
			if err != nil {
				return err
			}
			_, err = createController(cmd.OutOrStdout(), base, args[0], options)
			return err
		},
	}
	cmd.Flags().BoolVarP(&options.Resource, "resource", "r", false, "write a resource controller for a model's HTML pages")
	cmd.Flags().BoolVar(&options.API, "api", false, "write a JSON resource controller")
	cmd.Flags().StringVar(&options.Model, "model", "", "the model the resource controller acts on, a type in app/models")
	return cmd
}

// controllerOptions select the kind of controller.
type controllerOptions struct {
	Resource bool
	API      bool
	Model    string
}

// resourceNames are the names a resource controller's code, routes and
// views share, all derived from the model: Post -> /posts/{post},
// route posts.show, view posts.show.
type resourceNames struct {
	Model    string // Post
	Var      string // post: the view key
	Local    string // post: the Go variable, renamed where Var would not compile or would clash
	Plural   string // posts: the URL segment, route-name prefix and views directory
	PluralGo string // posts: the variable in the routes example
	Param    string // post: the route parameter
	Label    string // post: in flash messages
}

func namesFor(model string) resourceNames {
	snake := support.ToSnakeCase(model)
	plural := support.Str.Plural(snake)
	return resourceNames{
		Model:    model,
		Var:      lowerFirst(model),
		Local:    controllerLocal(lowerFirst(model)),
		Plural:   strings.ReplaceAll(plural, "_", "-"),
		PluralGo: lowerFirst(support.ToPascalCase(plural)),
		Param:    snake,
		Label:    strings.ReplaceAll(snake, "_", " "),
	}
}

// controllerReserved are the names the controller templates already
// use: their imports, receivers and locals.
var controllerReserved = map[string]bool{
	"models": true, "database": true, "http": true, "validation": true,
	"c": true, "r": true, "ctx": true, "req": true, "err": true, "page": true,
}

// controllerLocal is the Go variable a resource controller holds the
// model in: its lowercased name, unless that is a keyword, a predeclared
// identifier or a name the template already uses (Type, Req, Error).
func controllerLocal(name string) string {
	if token.IsKeyword(name) || types.Universe.Lookup(name) != nil || controllerReserved[name] {
		return name + "Model"
	}
	return name
}

func lowerFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}

func createController(out io.Writer, base, name string, options controllerOptions) (string, error) {
	// A path such as Api/PostController names the controller by its last
	// segment; every controller lives in app/controllers.
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	controllerName := support.ToPascalCase(name)
	if !strings.HasSuffix(controllerName, "Controller") {
		controllerName += "Controller"
	}
	baseName := strings.TrimSuffix(controllerName, "Controller")
	if !identifier.MatchString(baseName) {
		return "", fmt.Errorf("make:controller: %q is not a usable controller name", name)
	}

	path := filepath.Join(base, "app", "controllers", support.ToSnakeCase(baseName)+"_controller.go")
	data := map[string]any{
		"Package":   "controllers",
		"Name":      baseName,
		"LowerName": strings.ToLower(baseName),
	}

	templateName := "controller_simple.go.tmpl"
	if options.Resource || options.API {
		model, ok, err := modelFor(base, options.Model, baseName, "")
		if err != nil {
			return "", fmt.Errorf("make:controller: %w", err)
		}
		if !ok {
			guess := support.Str.Singular(baseName)
			model, err = findModel(base, guess)
			if err != nil {
				return "", fmt.Errorf("make:controller: a resource controller binds a model: %w, or pass --model", err)
			}
		}
		module, err := appModule(base)
		if err != nil {
			return "", fmt.Errorf("make:controller: a resource controller imports app/models, so it needs the application's module path: %w", err)
		}
		data["Module"] = module
		data["R"] = namesFor(model.Name)
		templateName = "controller.go.tmpl"
		if options.API {
			templateName = "controller_api.go.tmpl"
		}
	}

	content, err := render(templateName, data)
	if err != nil {
		return "", err
	}
	if err := writeGenerated(path, content); err != nil {
		return "", fmt.Errorf("make:controller: %w", err)
	}
	fmt.Fprintf(out, "✓ Controller created: %s\n", relativeToBase(base, path))
	if r, ok := data["R"].(resourceNames); ok {
		if options.API {
			fmt.Fprintf(out, "  Register its routes in routes/api.go - the controller's comment lists them.\n")
		} else {
			fmt.Fprintf(out, "  Register its routes in routes/web.go - the controller's comment lists them -\n"+
				"  and write its views: make:view %[1]s.index, %[1]s.create, %[1]s.show and %[1]s.edit.\n", r.Plural)
		}
	}
	return path, nil
}

// MakeModelCommand creates the make:model command.
func MakeModelCommand(app contracts.Application) *cobra.Command {
	return makeModelCommand(appRoot(app))
}

// modelOptions are make:model's companions, Laravel's -mfsc flags.
type modelOptions struct {
	Migration, Factory, Seeder, Policy, Controller, Resource, API, All bool
}

func makeModelCommand(root projectRoot) *cobra.Command {
	var options modelOptions
	cmd := &cobra.Command{
		Use:   "make:model <name>",
		Short: "Create a new model",
		Long: `Create a new model in app/models and regenerate the table descriptors.

The flags write its companions as well, like Laravel's make:model -mfc:
a create-table migration, a factory, a seeder, a policy and a
controller. -a writes all of them, with a resource controller.`,
		Example: `  make:model Post
  make:model Post -mf
  make:model Post -a`,
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			base, err := root()
			if err != nil {
				return err
			}
			return createModelWith(cmd.OutOrStdout(), base, args[0], options)
		},
	}
	flags := cmd.Flags()
	flags.BoolVarP(&options.Migration, "migration", "m", false, "also write a create-table migration")
	flags.BoolVarP(&options.Factory, "factory", "f", false, "also write a factory")
	flags.BoolVarP(&options.Seeder, "seed", "s", false, "also write a seeder")
	flags.BoolVarP(&options.Policy, "policy", "p", false, "also write a policy")
	flags.BoolVarP(&options.Controller, "controller", "c", false, "also write a controller")
	flags.BoolVarP(&options.Resource, "resource", "r", false, "make the controller a resource controller")
	flags.BoolVar(&options.API, "api", false, "make the controller a JSON resource controller")
	flags.BoolVarP(&options.All, "all", "a", false, "write the migration, factory, seeder, policy and resource controller")
	return cmd
}

// createModelWith writes the model, then each companion asked for. The
// model comes first, so the companions find it.
func createModelWith(out io.Writer, base, name string, options modelOptions) error {
	model, err := createModel(out, base, name)
	if err != nil {
		return err
	}
	if options.All {
		options.Migration, options.Factory, options.Seeder, options.Policy = true, true, true, true
		if !options.API {
			options.Resource = true
		}
	}
	if options.Resource || options.API {
		options.Controller = true
	}

	if options.Migration {
		table := support.Str.Plural(support.ToSnakeCase(model))
		if _, err := createMigration(out, base, "create_"+table+"_table", migrationOptions{}); err != nil {
			return err
		}
	}
	if options.Factory {
		if _, err := generateFile(out, base, makeFactorySpec, model, map[string]string{"model": model}); err != nil {
			return err
		}
	}
	if options.Seeder {
		if err := writeStub(out, base, "database/seeders", model+"Seeder", "seeder.go.tmpl", map[string]any{
			"Name": model + "Seeder", "LowerName": support.ToSnakeCase(model + "Seeder"),
		}); err != nil {
			return err
		}
	}
	if options.Policy {
		if _, err := generateFile(out, base, makePolicySpec, model, map[string]string{"model": model}); err != nil {
			return err
		}
	}
	if options.Controller {
		if _, err := createController(out, base, model+"Controller", controllerOptions{
			Resource: options.Resource, API: options.API, Model: model,
		}); err != nil {
			return err
		}
	}
	return nil
}

// createModel writes a model and regenerates the table descriptors,
// returning the model's type name.
func createModel(out io.Writer, base, name string) (string, error) {
	modelName := support.ToPascalCase(name)
	if !identifier.MatchString(modelName) {
		return "", fmt.Errorf("make:model: %q is not a usable model name", name)
	}

	dir := filepath.Join(base, "app", "models")
	path := filepath.Join(dir, support.ToSnakeCase(modelName)+".go")

	content, err := render("model.go.tmpl", map[string]string{
		"Name":      modelName,
		"LowerName": strings.ToLower(modelName),
		"TableName": support.Str.Plural(support.ToSnakeCase(modelName)),
	})
	if err != nil {
		return "", err
	}
	if err := writeGenerated(path, content); err != nil {
		return "", fmt.Errorf("make:model: %w", err)
	}
	fmt.Fprintf(out, "✓ Model created: %s\n", relativeToBase(base, path))

	writeDescriptors(out, base, dir)
	return modelName, nil
}

// writeDescriptors regenerates the models' table descriptors -
// models.Widgets.Query(), models.Widgets.Name. A problem in another model
// is that model's to fix, and does not undo the one just written.
func writeDescriptors(out io.Writer, base, dir string) {
	if err := modelgen.Write(dir); err != nil {
		fmt.Fprintf(out, "! Table descriptors not updated: %v\n  Fix it, then run `genesys models`.\n", err)
		return
	}
	fmt.Fprintf(out, "✓ Table descriptors updated: %s\n", relativeToBase(base, filepath.Join(dir, modelgen.FileName)))
}

// MakeMiddlewareCommand creates the make:middleware command.
func MakeMiddlewareCommand(app contracts.Application) *cobra.Command {
	return makeMiddlewareCommand(appRoot(app))
}

func makeMiddlewareCommand(root projectRoot) *cobra.Command {
	return &cobra.Command{
		Use:          "make:middleware <name>",
		Short:        "Create a new middleware",
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			base, err := root()
			if err != nil {
				return err
			}
			name := strings.TrimSuffix(support.ToPascalCase(args[0]), "Middleware")
			return writeStub(cmd.OutOrStdout(), base, "app/middleware", name, "middleware.go.tmpl", map[string]any{
				"Package":   "middleware",
				"Name":      name,
				"LowerName": strings.ToLower(name),
			})
		},
	}
}

// MakeProviderCommand creates the make:provider command.
func MakeProviderCommand(app contracts.Application) *cobra.Command {
	return makeProviderCommand(appRoot(app))
}

func makeProviderCommand(root projectRoot) *cobra.Command {
	return &cobra.Command{
		Use:          "make:provider <name>",
		Short:        "Create a new service provider",
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			base, err := root()
			if err != nil {
				return err
			}
			name := strings.TrimSuffix(support.ToPascalCase(args[0]), "ServiceProvider")
			return writeStub(cmd.OutOrStdout(), base, "app/providers", name+"_provider", "provider.go.tmpl", map[string]any{
				"Package":   "providers",
				"Name":      name,
				"LowerName": strings.ToLower(name),
			})
		},
	}
}

// render executes a template. Go output is gofmt-formatted, so what a
// generator writes passes the formatting check a project's CI runs
// without anyone touching it first; a template that renders invalid Go
// is reported here rather than written to disk.
func render(templateName string, data any) ([]byte, error) {
	tmpl, err := template.New(templateName).Funcs(template.FuncMap{
		"lowerFirst": lowerFirst,
	}).ParseFS(templates.FS, templateName)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return nil, err
	}
	if !strings.HasSuffix(templateName, ".go.tmpl") {
		return buf.Bytes(), nil
	}
	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return nil, fmt.Errorf("template %s rendered invalid Go: %w\n%s", templateName, err, buf.Bytes())
	}
	return formatted, nil
}
