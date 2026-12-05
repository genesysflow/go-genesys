package vet

import (
	"go/ast"
	"go/types"
	"reflect"
	"regexp"
	"strings"

	"github.com/genesysflow/go-genesys/support"
)

// model is what the database package reads from a model struct: its
// columns, its relations and the related model of each, and its field
// names (for WithCount's <Relation>Count field).
type model struct {
	name      string
	columns   map[string]bool
	relations map[string]types.Type // nil for morphTo, whose type varies by row
	relTags   map[string]string
	fields    map[string]bool
}

// modelOf reads a model the way the database package does at run time -
// embedded structs flattened, `db:"-"` and relation fields kept out of the
// columns - or returns nil for a type that is not a struct.
func (v *vetter) modelOf(t types.Type) *model {
	if t == nil {
		return nil
	}
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	if cached, ok := v.models[t]; ok {
		return cached
	}
	st, ok := t.Underlying().(*types.Struct)
	if !ok {
		return nil
	}

	m := &model{
		name:      types.TypeString(t, func(p *types.Package) string { return p.Name() }),
		columns:   map[string]bool{},
		relations: map[string]types.Type{},
		relTags:   map[string]string{},
		fields:    map[string]bool{},
	}
	v.models[t] = m
	collectModel(st, m, map[*types.Struct]bool{})
	return m
}

func collectModel(st *types.Struct, m *model, seen map[*types.Struct]bool) {
	collectColumns(st, m.columns, map[*types.Struct]bool{})
	collectRelations(st, m.relations, m.relTags, map[*types.Struct]bool{})
	collectFields(st, m.fields, seen)
}

// embeddedStruct is the struct an embedded field flattens into, the way
// the database package flattens it.
func embeddedStruct(field *types.Var) (*types.Struct, bool) {
	if !field.Embedded() {
		return nil, false
	}
	st, ok := field.Type().Underlying().(*types.Struct)
	return st, ok
}

// collectColumns mirrors the database package's collectFields.
func collectColumns(st *types.Struct, out map[string]bool, seen map[*types.Struct]bool) {
	if seen[st] {
		return
	}
	seen[st] = true
	for i := range st.NumFields() {
		field := st.Field(i)
		if !field.Exported() {
			continue
		}
		tag := reflect.StructTag(st.Tag(i))
		if embedded, ok := embeddedStruct(field); ok && tag.Get("db") == "" {
			collectColumns(embedded, out, seen)
			continue
		}
		column, _, _ := strings.Cut(tag.Get("db"), ",")
		if column == "-" || tag.Get("rel") != "" {
			continue
		}
		if column == "" {
			column = support.ToSnakeCase(field.Name())
		}
		out[column] = true
	}
}

// collectRelations mirrors the database package's collectRelations.
func collectRelations(st *types.Struct, out map[string]types.Type, tags map[string]string, seen map[*types.Struct]bool) {
	if seen[st] {
		return
	}
	seen[st] = true
	for i := range st.NumFields() {
		field := st.Field(i)
		if !field.Exported() {
			continue
		}
		tag := reflect.StructTag(st.Tag(i))
		if embedded, ok := embeddedStruct(field); ok && tag.Get("rel") == "" {
			collectRelations(embedded, out, tags, seen)
			continue
		}
		if tag.Get("rel") != "" {
			out[field.Name()] = relatedModel(field.Type())
			tags[field.Name()] = tag.Get("rel")
		}
	}
}

// collectFields lists every field name reachable as a promoted field.
func collectFields(st *types.Struct, out map[string]bool, seen map[*types.Struct]bool) {
	if seen[st] {
		return
	}
	seen[st] = true
	for i := range st.NumFields() {
		field := st.Field(i)
		out[field.Name()] = true
		if embedded, ok := embeddedStruct(field); ok {
			collectFields(embedded, out, seen)
		}
	}
}

// relatedModel is the model a relation field holds: the element of a
// slice, through pointers. A morphTo field is an interface and has none.
func relatedModel(t types.Type) types.Type {
	for {
		switch u := t.(type) {
		case *types.Pointer:
			t = u.Elem()
			continue
		case *types.Slice:
			t = u.Elem()
			continue
		}
		break
	}
	if _, ok := t.Underlying().(*types.Struct); !ok {
		return nil
	}
	return t
}

// modelArg is the model type a generic call was instantiated with, or nil
// when it is a type parameter - a helper over any model, which no single
// model's names can be checked against.
func (w *walker) modelArg(call *ast.CallExpr, c callee) types.Type {
	var args *types.TypeList
	if c.recv != "" {
		// The receiver as instantiated at this call: the method object
		// itself may be the generic one, receiving ModelQuery[T].
		sel, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr)
		if !ok {
			return nil
		}
		selection, ok := w.pkg.TypesInfo.Selections[sel]
		if !ok {
			return nil
		}
		if named := namedOf(selection.Recv()); named != nil {
			args = named.TypeArgs()
		}
	} else {
		fun := ast.Unparen(call.Fun)
		if index, ok := fun.(*ast.IndexExpr); ok {
			fun = index.X
		}
		if index, ok := fun.(*ast.IndexListExpr); ok {
			fun = index.X
		}
		var ident *ast.Ident
		switch f := fun.(type) {
		case *ast.Ident:
			ident = f
		case *ast.SelectorExpr:
			ident = f.Sel
		}
		if ident != nil {
			args = w.pkg.TypesInfo.Instances[ident].TypeArgs
		}
	}
	if args == nil || args.Len() == 0 {
		return nil
	}
	t := args.At(0)
	if _, isParam := t.(*types.TypeParam); isParam {
		return nil
	}
	return t
}

var (
	relationMethods = []string{"With", "Has", "DoesntHave", "WhereHas", "OrWhereHas"}
	columnMethods   = []string{
		"Where", "OrWhere", "WhereIn", "WhereNull", "WhereNotNull",
		"OrderBy", "OrderByDesc", "Latest", "Increment", "Decrement",
	}
	// loadFunctions are the relation loaders, with the index their paths
	// start at.
	loadFunctions = map[string]int{"Load": 1, "LoadAll": 1, "LoadScoped": 2, "LoadAllScoped": 2, "LoadOn": 3}

	// plainColumn is a column name and nothing else: "slug", not
	// "posts.slug" or "count(*)", which this check leaves alone.
	plainColumn = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

func (w *walker) modelCall(call *ast.CallExpr, c callee) {
	if c.pkg != databasePath {
		return
	}

	switch {
	case c.recv == "ModelQuery" && contains(relationMethods, c.name):
		n := len(call.Args)
		if c.name == "WhereHas" || c.name == "OrWhereHas" {
			n = 1
		}
		w.relationPaths(call, c, call.Args[:min(n, len(call.Args))])
		if n == 1 {
			w.whereHasClosure(call, c)
		}

	case c.is(databasePath, "ModelQuery", "WithCount"):
		t := w.modelArg(call, c)
		m := w.v.modelOf(t)
		if m == nil {
			return
		}
		for _, arg := range call.Args {
			name, ok := w.stringValue(arg)
			if !ok {
				continue
			}
			if _, ok := m.relations[name]; !ok {
				w.v.report(w.pos(arg), "relation", "%s has no relation %q", m.name, name)
				continue
			}
			if !m.fields[name+"Count"] {
				w.v.report(w.pos(arg), "relation", "WithCount(%q) needs a %sCount field on %s", name, name, m.name)
			}
		}

	case c.recv == "ModelQuery" && contains(columnMethods, c.name):
		if len(call.Args) == 0 || w.chainLeavesTheModel(call) {
			return
		}
		w.column(call.Args[0], w.modelArg(call, c))

	case c.recv == "" && c.name == "FirstWhere":
		if len(call.Args) > 0 {
			w.column(call.Args[0], w.modelArg(call, c))
		}

	case c.recv == "":
		if start, ok := loadFunctions[c.name]; ok && start <= len(call.Args) {
			w.relationPaths(call, c, call.Args[start:])
		}
	}
}

func contains(list []string, s string) bool {
	for _, item := range list {
		if item == s {
			return true
		}
	}
	return false
}

// chainLeavesTheModel reports whether the query reached this call through
// Builder or Scope, either of which may join another table whose columns
// a condition can then name.
func (w *walker) chainLeavesTheModel(call *ast.CallExpr) bool {
	expr := call.Fun
	for {
		sel, ok := expr.(*ast.SelectorExpr)
		if !ok {
			return false
		}
		inner, ok := sel.X.(*ast.CallExpr)
		if !ok {
			return false
		}
		if c, ok := w.callee(inner); ok && c.pkg == databasePath && (c.name == "Builder" || c.name == "Scope") {
			return true
		}
		expr = inner.Fun
	}
}

func (w *walker) column(arg ast.Expr, t types.Type) {
	m := w.v.modelOf(t)
	if t == nil || m == nil {
		return
	}
	name, ok := w.stringValue(arg)
	if !ok || !plainColumn.MatchString(name) {
		return
	}
	if !m.columns[name] {
		w.v.report(w.pos(arg), "column", "%s has no column %q", m.name, name)
	}
}

// relationPaths checks dotted relation paths - "Comments.Author" -
// relation by relation.
func (w *walker) relationPaths(call *ast.CallExpr, c callee, args []ast.Expr) {
	t := w.modelArg(call, c)
	if t == nil {
		return
	}
	for _, arg := range args {
		path, ok := w.stringValue(arg)
		if !ok {
			continue
		}
		current := t
		for _, name := range strings.Split(path, ".") {
			m := w.v.modelOf(current)
			if m == nil {
				break
			}
			related, ok := m.relations[name]
			if !ok {
				w.v.report(w.pos(arg), "relation", "%s has no relation %q", m.name, name)
				break
			}
			if related == nil {
				break // morphTo: the next step depends on the row
			}
			current = related
		}
	}
}
