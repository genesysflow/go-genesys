// Package modelgen writes the table descriptors for a package of models:
// for each model, a variable naming its columns and relations as fields,
//
//	var Posts = struct {
//	    database.Table[Post]
//	    ID, Title, Slug string // columns
//	    Author, Comments string // relations
//	}{...}
//
// so queries say models.Posts.Slug and models.Posts.Author where they
// would otherwise say "slug" and "Author", and a renamed or removed field
// is a compile error at every place that used it.
//
// The models are read from source, never compiled, so descriptors can be
// regenerated after a change that left the old ones referring to fields
// that no longer exist. `genesys models` runs it; `genesys models --check`
// fails when the descriptors on disk are out of date.
package modelgen

import (
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/build"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/genesysflow/go-genesys/database"
	"github.com/genesysflow/go-genesys/support"
	"github.com/jinzhu/inflection"
)

// FileName is the file the descriptors are written to, beside the models.
const FileName = "tables_gen.go"

const databasePath = "github.com/genesysflow/go-genesys/database"

// reserved are the descriptor's own methods, which a field of the same
// name would hide.
var reserved = map[string]bool{"Table": true, "TableName": true, "Query": true, "Find": true}

// Generate returns the descriptor source for the models in dir, or nil
// when the package holds no models.
func Generate(dir string) ([]byte, error) {
	pkg, err := load(dir)
	if err != nil {
		return nil, err
	}
	if len(pkg.models) == 0 {
		return nil, nil
	}

	var problems []error
	var tables []table
	claimed := map[string]string{} // descriptor name -> the model it describes
	for _, name := range pkg.models {
		t, err := pkg.describe(name)
		if err != nil {
			problems = append(problems, err)
			continue
		}
		if existing, taken := pkg.identifiers[t.variable]; taken {
			problems = append(problems, fmt.Errorf("%s: the descriptor for %s would be named %s, which %s already declares",
				dir, name, t.variable, existing))
			continue
		}
		if other, taken := claimed[t.variable]; taken {
			problems = append(problems, fmt.Errorf("%s: the descriptors for %s and %s would both be named %s",
				dir, other, name, t.variable))
			continue
		}
		claimed[t.variable] = name
		tables = append(tables, t)
	}
	if err := errors.Join(problems...); err != nil {
		return nil, err
	}

	return render(pkg.name, tables)
}

// Write regenerates the descriptors in dir, removing the file when the
// package no longer holds any models.
func Write(dir string) error {
	source, err := Generate(dir)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, FileName)
	if source == nil {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	return os.WriteFile(path, source, 0o644)
}

// ErrStale is returned by Check when the descriptors on disk differ from
// what the models describe.
var ErrStale = errors.New("the table descriptors are out of date: run `genesys models`")

// Check reports whether the descriptors in dir match the models, without
// writing anything: the CI and test-suite form of Write.
func Check(dir string) error {
	want, err := Generate(dir)
	if err != nil {
		return err
	}
	have, err := os.ReadFile(filepath.Join(dir, FileName))
	if os.IsNotExist(err) {
		have, err = nil, nil
	}
	if err != nil {
		return err
	}
	if !bytes.Equal(want, have) {
		return fmt.Errorf("%s: %w", filepath.Join(dir, FileName), ErrStale)
	}
	return nil
}

// pkg is the parsed models package.
type pkg struct {
	name        string
	structs     map[string]*structDecl
	models      []string          // the package's models (see isModel), in source order
	identifiers map[string]string // package-level names, to where they are declared
}

type structDecl struct {
	spec     *ast.StructType
	database string // the file's name for the database package, "" when not imported
	pos      token.Position
}

func load(dir string) (*pkg, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}

	fset := token.NewFileSet()
	p := &pkg{structs: map[string]*structDecl{}, identifiers: map[string]string{}}
	var order []string
	tableNamers := map[string]bool{} // types declaring a TableName method

	// A file named for one platform - post_linux.go, post_windows_amd64.go
	// - is compiled on that platform alone, so, like a //go:build file,
	// its declarations cannot be relied on. A context set to no real
	// platform matches none of those names.
	platforms := build.Default
	platforms.GOOS, platforms.GOARCH = "genesys", "genesys"
	platforms.BuildTags, platforms.ToolTags, platforms.ReleaseTags = nil, nil, nil
	platforms.CgoEnabled = false

	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || name == FileName {
			continue
		}
		if matches, err := platforms.MatchFile(dir, name); err != nil {
			return nil, err
		} else if !matches {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		if buildConstrained(file) {
			continue
		}
		if p.name == "" {
			p.name = file.Name.Name
		} else if p.name != file.Name.Name {
			return nil, fmt.Errorf("%s: more than one package (%s, %s)", dir, p.name, file.Name.Name)
		}

		databaseName := ""
		for _, spec := range file.Imports {
			path, _ := strconv.Unquote(spec.Path.Value)
			if path != databasePath {
				continue
			}
			databaseName = "database"
			if spec.Name != nil {
				databaseName = spec.Name.Name
			}
		}

		for _, decl := range file.Decls {
			switch decl := decl.(type) {
			case *ast.FuncDecl:
				if decl.Recv == nil {
					p.identifiers[decl.Name.Name] = "a function in " + name
				} else if decl.Name.Name == "TableName" && len(decl.Recv.List) == 1 {
					if receiver := receiverTypeName(decl.Recv.List[0].Type); receiver != "" {
						tableNamers[receiver] = true
					}
				}
			case *ast.GenDecl:
				for _, spec := range decl.Specs {
					switch spec := spec.(type) {
					case *ast.TypeSpec:
						p.identifiers[spec.Name.Name] = "a type in " + name
						if st, ok := spec.Type.(*ast.StructType); ok && spec.TypeParams == nil {
							p.structs[spec.Name.Name] = &structDecl{spec: st, database: databaseName, pos: fset.Position(spec.Pos())}
							order = append(order, spec.Name.Name)
						}
					case *ast.ValueSpec:
						for _, ident := range spec.Names {
							p.identifiers[ident.Name] = "a declaration in " + name
						}
					}
				}
			}
		}
	}

	embedded := map[string]bool{} // structs another struct of the package embeds
	for _, name := range order {
		for _, field := range p.structs[name].spec.Fields.List {
			if ident, ok := field.Type.(*ast.Ident); ok && len(field.Names) == 0 {
				embedded[ident.Name] = true
			}
		}
	}
	for _, name := range order {
		if p.isModel(name, embedded, tableNamers) {
			p.models = append(p.models, name)
		}
	}
	return p, nil
}

// isModel reports whether a struct is one of the package's models. The
// database package accepts any struct as a model, database.Model or not,
// so the generator takes, besides every struct embedding database.Model,
// each exported struct that says it maps a table - a TableName method,
// or a field tagged db or rel - unless another struct of the package
// embeds it: that is a set of shared columns, not a table of its own.
// A struct with none of these marks cannot be told from a plain Go type
// and gets no descriptor.
func (p *pkg) isModel(name string, embedded, tableNamers map[string]bool) bool {
	if p.embedsModel(name, map[string]bool{}) {
		return true
	}
	if embedded[name] || !ast.IsExported(name) {
		return false
	}
	return tableNamers[name] || p.hasTaggedField(name, map[string]bool{})
}

// hasTaggedField reports whether a struct has a field tagged db or rel,
// directly or through another of the package's structs it embeds.
func (p *pkg) hasTaggedField(name string, seen map[string]bool) bool {
	decl, ok := p.structs[name]
	if !ok || seen[name] {
		return false
	}
	seen[name] = true
	for _, field := range decl.spec.Fields.List {
		if field.Tag != nil {
			if raw, err := strconv.Unquote(field.Tag.Value); err == nil {
				tag := reflect.StructTag(raw)
				if column, _, _ := strings.Cut(tag.Get("db"), ","); column != "" && column != "-" {
					return true
				}
				if tag.Get("rel") != "" {
					return true
				}
			}
		}
		if ident, ok := field.Type.(*ast.Ident); ok && len(field.Names) == 0 && p.hasTaggedField(ident.Name, seen) {
			return true
		}
	}
	return false
}

// receiverTypeName is the type a method is declared on: T for (T) and (*T).
func receiverTypeName(expr ast.Expr) string {
	if star, ok := expr.(*ast.StarExpr); ok {
		expr = star.X
	}
	if ident, ok := expr.(*ast.Ident); ok {
		return ident.Name
	}
	return ""
}

// buildConstrained reports whether a file carries a //go:build line; such
// a file may or may not be compiled, so its declarations cannot be relied
// on either way, and it is left out.
func buildConstrained(file *ast.File) bool {
	for _, group := range file.Comments {
		if group.Pos() >= file.Package {
			break
		}
		for _, comment := range group.List {
			if strings.HasPrefix(comment.Text, "//go:build") {
				return true
			}
		}
	}
	return false
}

// embedsModel reports whether a struct embeds database.Model, directly or
// through another of the package's structs.
func (p *pkg) embedsModel(name string, seen map[string]bool) bool {
	decl, ok := p.structs[name]
	if !ok || seen[name] {
		return false
	}
	seen[name] = true
	for _, field := range decl.spec.Fields.List {
		if len(field.Names) > 0 {
			continue
		}
		switch typ := field.Type.(type) {
		case *ast.SelectorExpr:
			if pkgIdent, ok := typ.X.(*ast.Ident); ok && decl.database != "" &&
				pkgIdent.Name == decl.database && typ.Sel.Name == "Model" {
				return true
			}
		case *ast.Ident:
			if p.embedsModel(typ.Name, seen) {
				return true
			}
		}
	}
	return false
}

// table is one model's descriptor.
type table struct {
	model     string
	variable  string
	columns   []entry
	relations []entry
}

type entry struct {
	field string // the Go name, which becomes the descriptor's field
	value string // the column, or the relation name With accepts
	depth int
}

// describe walks a model the way the database package does at runtime -
// embedded structs flattened, the shallower of two same-named columns
// winning, `db:"-"` skipped, `rel` fields as relations - so the
// descriptor names exactly what queries accept.
func (p *pkg) describe(model string) (table, error) {
	t := table{model: model, variable: inflection.Plural(model)}
	if t.variable == model {
		t.variable = model + "Table"
	}
	if err := p.collect(model, 0, &t, map[string]bool{}); err != nil {
		return table{}, err
	}

	var problems []error
	byField := map[string]string{}
	for _, list := range [][]entry{t.columns, t.relations} {
		for _, e := range list {
			if reserved[e.field] {
				problems = append(problems, fmt.Errorf("%s.%s: the descriptor's %s method would hide it; rename the field",
					model, e.field, e.field))
			}
			if other, dup := byField[e.field]; dup && other != e.value {
				problems = append(problems, fmt.Errorf("%s.%s: names both %q and %q", model, e.field, other, e.value))
			}
			byField[e.field] = e.value
		}
	}
	return t, errors.Join(problems...)
}

func (p *pkg) collect(name string, depth int, t *table, seen map[string]bool) error {
	if seen[name] {
		return fmt.Errorf("%s: embeds itself", name)
	}
	seen[name] = true
	decl := p.structs[name]

	for _, field := range decl.spec.Fields.List {
		tag := reflect.StructTag("")
		if field.Tag != nil {
			raw, err := strconv.Unquote(field.Tag.Value)
			if err != nil {
				return fmt.Errorf("%s: malformed struct tag %s", decl.pos, field.Tag.Value)
			}
			tag = reflect.StructTag(raw)
		}

		// Embedded fields.
		if len(field.Names) == 0 {
			if tag.Get("db") != "" || tag.Get("rel") != "" {
				return fmt.Errorf("%s: an embedded field with a db or rel tag is not supported", decl.pos)
			}
			switch typ := field.Type.(type) {
			case *ast.SelectorExpr:
				if pkgIdent, ok := typ.X.(*ast.Ident); ok && pkgIdent.Name == decl.database && typ.Sel.Name == "Model" {
					for _, column := range modelColumns() {
						t.addColumn(entry{field: column.field, value: column.value, depth: depth + 1})
					}
					continue
				}
				return fmt.Errorf("%s: %s embeds %s.%s, whose columns cannot be read from this package; embed database.Model or a struct declared here",
					decl.pos, name, typ.X, typ.Sel.Name)
			case *ast.Ident:
				if p.structs[typ.Name] == nil {
					return fmt.Errorf("%s: %s embeds %s, which is not a struct declared in this package", decl.pos, name, typ.Name)
				}
				if err := p.collect(typ.Name, depth+1, t, seen); err != nil {
					return err
				}
				continue
			default:
				return fmt.Errorf("%s: %s has an embedded field the generator does not understand", decl.pos, name)
			}
		}

		for _, ident := range field.Names {
			if !ident.IsExported() {
				continue
			}
			if tag.Get("rel") != "" {
				t.relations = append(t.relations, entry{field: ident.Name, value: ident.Name, depth: depth})
				continue
			}
			column, _, _ := strings.Cut(tag.Get("db"), ",")
			if column == "-" {
				continue
			}
			if column == "" {
				column = support.ToSnakeCase(ident.Name)
			}
			t.addColumn(entry{field: ident.Name, value: column, depth: depth})
		}
	}
	delete(seen, name)
	return nil
}

// addColumn records a column, the shallower field winning when two name
// the same column - the database package's rule.
func (t *table) addColumn(e entry) {
	for i, existing := range t.columns {
		if existing.value == e.value {
			if e.depth < existing.depth {
				t.columns[i] = e
			}
			return
		}
	}
	t.columns = append(t.columns, e)
}

// modelColumns are database.Model's columns, read from the type itself so
// they never drift from it.
func modelColumns() []entry {
	var out []entry
	typ := reflect.TypeFor[database.Model]()
	for i := range typ.NumField() {
		field := typ.Field(i)
		if !field.IsExported() {
			continue
		}
		column, _, _ := strings.Cut(field.Tag.Get("db"), ",")
		if column == "-" {
			continue
		}
		if column == "" {
			column = support.ToSnakeCase(field.Name)
		}
		out = append(out, entry{field: field.Name, value: column})
	}
	return out
}

func render(packageName string, tables []table) ([]byte, error) {
	var b bytes.Buffer
	b.WriteString("// Code generated by `genesys models`; DO NOT EDIT.\n\n")
	fmt.Fprintf(&b, "package %s\n\n", packageName)
	fmt.Fprintf(&b, "import %q\n", databasePath)

	for _, t := range tables {
		fmt.Fprintf(&b, "\n// %s names %s's columns and relations.\n", t.variable, t.model)
		fmt.Fprintf(&b, "var %s = struct {\n\tdatabase.Table[%s]\n", t.variable, t.model)
		if len(t.columns) > 0 {
			b.WriteString("\n\t// Columns.\n")
			for _, c := range t.columns {
				fmt.Fprintf(&b, "\t%s string\n", c.field)
			}
		}
		if len(t.relations) > 0 {
			b.WriteString("\n\t// Relations.\n")
			for _, r := range t.relations {
				fmt.Fprintf(&b, "\t%s string\n", r.field)
			}
		}
		fmt.Fprintf(&b, "}{\n\tTable: database.TableFor[%s](),\n", t.model)
		for _, e := range slices.Concat(t.columns, t.relations) {
			fmt.Fprintf(&b, "\t%s: %q,\n", e.field, e.value)
		}
		b.WriteString("}\n")
	}

	source, err := format.Source(b.Bytes())
	if err != nil {
		return nil, fmt.Errorf("modelgen: formatting the descriptors: %w", err)
	}
	return source, nil
}
