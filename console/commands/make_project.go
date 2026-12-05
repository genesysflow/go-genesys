package commands

import (
	"errors"
	"fmt"
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/genesysflow/go-genesys/console/cli"
	"github.com/genesysflow/go-genesys/contracts"
	"github.com/genesysflow/go-genesys/support"
	"github.com/spf13/cobra"
)

// projectRoot locates the application a generator writes into. Inside
// the application's own CLI it is the application's base path; in the
// genesys binary it is the project around the working directory, found
// when the command runs rather than when the CLI starts, so `genesys new`
// works anywhere.
type projectRoot func() (string, error)

// appRoot is the root of a running application.
func appRoot(app contracts.Application) projectRoot {
	return func() (string, error) { return app.BasePath(), nil }
}

// ProjectRoot finds the application around the working directory: the
// nearest directory, walking up, that holds a go.mod.
func ProjectRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("no go.mod in this directory or any above it: run this from inside a Go-Genesys project")
		}
		dir = parent
	}
}

// Generators returns every make:* command, writing into the project root
// locates. The genesys binary offers them this way, so a generator runs
// without compiling the application - and so still works while the
// application does not build, which is exactly when a migration or a
// model is half written.
func Generators(root func() (string, error)) []*cobra.Command {
	r := projectRoot(root)
	list := []*cobra.Command{
		makeMigrationCommand(r),
		makeControllerCommand(r),
		makeModelCommand(r),
		makeMiddlewareCommand(r),
		makeProviderCommand(r),
		makeJobCommand(r),
		makeEventCommand(r),
		makeListenerCommand(r),
		makeSeederCommand(r),
		makeRequestCommand(r),
		makeCommandCommand(r),
	}
	for _, command := range []func(projectRoot) *cli.Command{
		makePolicyCommand, makeMailCommand, makeNotificationCommand,
		makeFactoryCommand, makeResourceCommand, makeRuleCommand,
		makeObserverCommand, makeCastCommand, makeScopeCommand,
		makeChannelCommand, makeExceptionCommand, makeEnumCommand,
		makeTestCommand, makeViewCommand, makeComponentCommand,
		makeAuthCommand,
	} {
		// The command base's handlers read the project from r, never
		// from the context's application, which the genesys binary
		// does not have.
		list = append(list, command(r).Cobra(nil))
	}
	return list
}

// identifier is what a table, column or Go name passed on the command
// line must look like before it is written into source.
var identifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// checkIdentifier refuses a flag value that is not a plain identifier,
// so nothing typed on the command line can break out of the Go string
// or expression it is written into.
func checkIdentifier(flag, value string) error {
	if !identifier.MatchString(value) {
		return fmt.Errorf("--%s %q is not a valid name: use letters, digits and underscores", flag, value)
	}
	return nil
}

// structInfo is what a generator needs to know about a type declared in
// the application: its name, the fields it declares itself, and whether
// it embeds database.Model (and so has ID, CreatedAt and UpdatedAt).
type structInfo struct {
	Name        string
	Fields      map[string]string // field name -> type, for identifier-typed fields
	EmbedsModel bool
}

// declaredStructs reads the exported, non-generic struct types of the
// package in dir - the files the current build includes, tests aside.
// A missing directory is no structs, not an error.
func declaredStructs(dir string) ([]structInfo, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	var structs []structInfo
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
			return nil, fmt.Errorf("reading %s: %w", file, err)
		}
		for _, decl := range parsed.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.TYPE {
				continue
			}
			for _, spec := range gen.Specs {
				typeSpec := spec.(*ast.TypeSpec)
				if !typeSpec.Name.IsExported() || typeSpec.TypeParams != nil {
					continue
				}
				info := structInfo{Name: typeSpec.Name.Name, Fields: map[string]string{}}
				if st, ok := typeSpec.Type.(*ast.StructType); ok {
					for _, field := range st.Fields.List {
						if len(field.Names) == 0 {
							if sel, ok := field.Type.(*ast.SelectorExpr); ok && sel.Sel.Name == "Model" {
								info.EmbedsModel = true
							}
							continue
						}
						ident, ok := field.Type.(*ast.Ident)
						if !ok {
							continue
						}
						for _, name := range field.Names {
							info.Fields[name.Name] = ident.Name
						}
					}
				}
				structs = append(structs, info)
			}
		}
	}
	return structs, nil
}

// findModel finds the model a generator is asked to use among app/models'
// types: as given, in PascalCase, then ignoring case. A model that is not
// there is reported, naming the ones that are and how to make it.
func findModel(base, name string) (structInfo, error) {
	structs, err := declaredStructs(filepath.Join(base, "app", "models"))
	if err != nil {
		return structInfo{}, fmt.Errorf("reading app/models: %w", err)
	}

	pascal := support.ToPascalCase(name)
	for _, candidate := range []string{name, pascal} {
		for _, s := range structs {
			if s.Name == candidate {
				return s, nil
			}
		}
	}
	for _, s := range structs {
		if strings.EqualFold(s.Name, pascal) {
			return s, nil
		}
	}

	var known []string
	for _, s := range structs {
		known = append(known, s.Name)
	}
	slices.Sort(known)
	have := "none yet"
	if len(known) > 0 {
		have = strings.Join(known, ", ")
	}
	return structInfo{}, fmt.Errorf("app/models has no model %s (it has: %s); create it with make:model %s", pascal, have, pascal)
}

// modelFor resolves the model a generator works on: --model when given,
// otherwise the generator's own name with its suffix removed
// (ProjectPolicy -> Project). An explicit --model that is not there is
// an error; an inferred one that is not there is reported as missing
// with ok false, for the generator to decide.
func modelFor(base, flag, name, suffix string) (model structInfo, ok bool, err error) {
	if flag != "" {
		if err := checkIdentifier("model", flag); err != nil {
			return structInfo{}, false, err
		}
		model, err := findModel(base, flag)
		if err != nil {
			return structInfo{}, false, err
		}
		return model, true, nil
	}
	guess := strings.TrimSuffix(support.ToPascalCase(name), suffix)
	if guess == "" {
		return structInfo{}, false, nil
	}
	model, err = findModel(base, guess)
	if err != nil {
		return structInfo{}, false, nil
	}
	return model, true, nil
}

// descriptorName is the variable `genesys models` declares for a model:
// models.Posts for Post.
func descriptorName(model string) string {
	plural := support.Str.Plural(model)
	if plural == model {
		return model + "Table"
	}
	return plural
}
