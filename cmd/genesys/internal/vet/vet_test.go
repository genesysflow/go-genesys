package vet

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/tools/go/packages"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("../../../..")
	require.NoError(t, err)
	return root
}

// offline keeps the loader to the module cache: a test must not reach
// the network. The repository's own go.mod is read, never rewritten.
func offline() []string {
	return append(os.Environ(), "GOFLAGS=-mod=readonly", "GOPROXY=off", "GOWORK=off")
}

// offlineTemp is offline for a module made in a temporary directory,
// whose go.mod may need completing from the module cache.
func offlineTemp() []string {
	return append(os.Environ(), "GOFLAGS=-mod=mod", "GOPROXY=off", "GOWORK=off")
}

// The example uses every kind of name vet checks, correctly.
func TestTheExampleIsClean(t *testing.T) {
	if testing.Short() {
		t.Skip("type-checks the example")
	}
	report, err := Run(filepath.Join(repoRoot(t), "example"), offline())
	require.NoError(t, err)
	assert.Empty(t, report.Findings)
	assert.Empty(t, report.Skipped)
}

// seeded is an application with one mistake of each kind - and, beside
// each, the correct form, which must not be reported.
const seeded = `package app

import (
	"github.com/genesysflow/go-genesys/auth"
	"github.com/genesysflow/go-genesys/contracts"
	"github.com/genesysflow/go-genesys/database"
	genhttp "github.com/genesysflow/go-genesys/http"
)

type User struct {
	database.Model
	Name  string ` + "`db:\"name\"`" + `
	Posts      []*Post ` + "`rel:\"hasMany,fk:author_id\"`" + `
	PostsCount int64   ` + "`db:\"-\"`" + `
}

type Post struct {
	database.Model
	Title      string ` + "`db:\"title\"`" + `
	AuthorID   int64  ` + "`db:\"author_id\"`" + `
	Author     *User  ` + "`rel:\"belongsTo\"`" + `
}

type PostPolicy struct{}

func (PostPolicy) Update(user auth.Authenticatable, post *Post) bool { return true }

func Routes(r *genhttp.Router) {
	show := func(ctx *genhttp.Context) error {
		if ctx.Query("x") != "" {
			return ctx.RedirectToRoute("posts.indx").Send() // MISTAKE route
		}
		_ = ctx.RedirectToRoute("admin.posts.index")
		_ = ctx.View("posts.shwo") // MISTAKE view
		return ctx.View("posts.show")
	}

	r.Name("admin.").Prefix("/admin").Group(func(r *genhttp.Router) {
		r.Get("/posts", show).Name("posts.index")
		r.Get("/posts/{post}", show, auth.Authorize(PostPolicy.Update, "post"))
		r.Get("/posts/{id}/edit", show, auth.Authorize(PostPolicy.Update, "post")) // MISTAKE authorize
	})
}

const titleColumn = "title"

func Queries(cfg contracts.Config) {
	_, _ = database.Query[Post]().With("Author.Posts").Where(titleColumn, "x").Get()
	_, _ = database.Query[Post]().With("Autor").Get() // MISTAKE relation
	_, _ = database.Query[Post]().Where("titel", "x").Get() // MISTAKE column
	_, _ = Posts.Query().OrderBy("titel").Get() // MISTAKE column
	_, _ = database.Query[User]().WithCount("Posts").Get()
	_, _ = database.Query[Post]().WithCount("Author").Get() // MISTAKE relation: no AuthorCount field

	_ = cfg.GetString("app.name")
	_ = cfg.GetString("app.nmae") // MISTAKE config
	_ = cfg.GetString("cache.store") // no config/cache.yaml: not provable
	_ = cfg.GetString("app.secret") //genesys:vet-ignore
}

var Posts = struct{ database.Table[Post] }{database.TableFor[Post]()}

func Generic[T any]() {
	_, _ = database.Query[T]().Where("anything", 1).Get()
}
`

func seededApp(t *testing.T) string {
	t.Helper()
	root := repoRoot(t)
	dir := t.TempDir()
	files := map[string]string{
		"go.mod": "module example.test/app\n\ngo 1.26\n\nrequire github.com/genesysflow/go-genesys v0.0.0\n\n" +
			"replace github.com/genesysflow/go-genesys => " + root + "\n",
		"app.go":                          seeded,
		"config/app.yaml":                 "name: ${APP_NAME:-Seeded}\nkey: ${APP_KEY}\n",
		"resources/views/posts/show.html": `{{define "post-title"}}{{.title}}{{end}}`,
	}
	sum, err := os.ReadFile(filepath.Join(root, "go.sum"))
	require.NoError(t, err)
	files["go.sum"] = string(sum)

	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	}
	return dir
}

func TestEachSeededMistakeIsReportedOnce(t *testing.T) {
	if testing.Short() {
		t.Skip("type-checks a module")
	}
	dir := seededApp(t)
	report, err := Run(dir, offlineTemp())
	require.NoError(t, err)

	source := strings.Split(seeded, "\n")
	var got []string
	for _, f := range report.Findings {
		line := source[f.Pos.Line-1]
		require.Contains(t, line, "// MISTAKE "+f.Check, "reported %s, which is not a seeded mistake", f)
		got = append(got, f.Check)
	}
	sort.Strings(got)
	assert.Equal(t, []string{"authorize", "column", "column", "config", "relation", "relation", "route", "view"}, got)
	assert.Empty(t, report.Skipped)
}

func TestARouteNamedAtRunTimeTurnsTheRouteCheckOff(t *testing.T) {
	if testing.Short() {
		t.Skip("type-checks a module")
	}
	dir := seededApp(t)
	extra := `package app

import genhttp "github.com/genesysflow/go-genesys/http"

func More(r *genhttp.Router, name string) {
	r.Get("/more", func(*genhttp.Context) error { return nil }).Name(name)
}
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "more.go"), []byte(extra), 0o600))

	report, err := Run(dir, offlineTemp())
	require.NoError(t, err)
	for _, f := range report.Findings {
		assert.NotEqual(t, "route", f.Check, "with a name unknown until run time, no route name can be proved missing")
	}
	require.Len(t, report.Skipped, 1)
	assert.Contains(t, report.Skipped[0], "route names")
}

func TestAnApplicationThatDoesNotCompileIsAnError(t *testing.T) {
	if testing.Short() {
		t.Skip("type-checks a module")
	}
	dir := seededApp(t)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "broken.go"), []byte("package app\n\nvar _ = undefinedThing\n"), 0o600))
	_, err := Run(dir, offlineTemp())
	assert.ErrorIs(t, err, ErrLoad)
}

// A requirement the go command cannot resolve - here one no package
// imports, absent from the module cache, with the proxy off - stops
// `go list` before it lists a package. That is an error, not a clean
// report.
func TestAnUnresolvableRequirementIsAnError(t *testing.T) {
	if testing.Short() {
		t.Skip("lists a module")
	}
	dir := seededApp(t)
	gomod := filepath.Join(dir, "go.mod")
	content, err := os.ReadFile(gomod)
	require.NoError(t, err)
	content = append(content, "\nrequire example.invalid/unresolvable v1.0.0\n"...)
	require.NoError(t, os.WriteFile(gomod, content, 0o600))

	_, err = Run(dir, offlineTemp())
	require.ErrorIs(t, err, ErrLoad)
	assert.Contains(t, err.Error(), "example.invalid/unresolvable")
}

// A module with no packages has nothing to report.
func TestAModuleWithNoPackagesIsClean(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.test/empty\n\ngo 1.26\n"), 0o600))
	report, err := Run(dir, offlineTemp())
	require.NoError(t, err)
	assert.Empty(t, report.Findings)
}

// vet reads models from types, modelgen from source, the database
// package by reflection: three readings of one set of rules. The
// example's generated descriptors pin vet's reading to modelgen's.
func TestModelReadingMatchesTheGeneratedDescriptors(t *testing.T) {
	if testing.Short() {
		t.Skip("type-checks the example")
	}
	modelsDir := filepath.Join(repoRoot(t), "example", "app", "models")
	want := descriptorNames(t, filepath.Join(modelsDir, "tables_gen.go"))

	pkgs, err := packages.Load(&packages.Config{
		Mode: packages.NeedTypes | packages.NeedName,
		Dir:  modelsDir,
		Env:  offline(),
	}, ".")
	require.NoError(t, err)
	require.Len(t, pkgs, 1)

	v := &vetter{models: map[types.Type]*model{}}
	scope := pkgs[0].Types.Scope()
	for typeName, names := range want {
		obj := scope.Lookup(typeName)
		require.NotNil(t, obj, typeName)
		m := v.modelOf(obj.Type())
		var got []string
		for column := range m.columns {
			got = append(got, column)
		}
		for relation := range m.relations {
			got = append(got, relation)
		}
		assert.ElementsMatch(t, names, got, typeName)
	}
}

// descriptorNames reads each generated descriptor's names, keyed by its
// model: `var Posts = struct{ database.Table[Post] ... }{ ID: "id", ... }`.
func descriptorNames(t *testing.T, path string) map[string][]string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	require.NoError(t, err)

	out := map[string][]string{}
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.VAR {
			continue
		}
		for _, spec := range gen.Specs {
			value := spec.(*ast.ValueSpec).Values[0].(*ast.CompositeLit)
			model := ""
			var names []string
			for _, elt := range value.Elts {
				kv := elt.(*ast.KeyValueExpr)
				if kv.Key.(*ast.Ident).Name == "Table" {
					index := kv.Value.(*ast.CallExpr).Fun.(*ast.IndexExpr)
					model = index.Index.(*ast.Ident).Name
					continue
				}
				name, err := strconv.Unquote(kv.Value.(*ast.BasicLit).Value)
				require.NoError(t, err)
				names = append(names, name)
			}
			out[model] = names
		}
	}
	require.NotEmpty(t, out)
	return out
}
