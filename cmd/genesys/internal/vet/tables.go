package vet

import (
	"go/ast"
	"go/types"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/genesysflow/go-genesys/support"
	"github.com/jinzhu/inflection"
)

func (v *vetter) tableNames() map[string]string {
	if v.modelTables == nil {
		v.modelTables = map[string]string{}
	}
	return v.modelTables
}

// tableOf is the table a model maps to, read the way the database
// package reads it: TableName() when the model has one - known here only
// when it returns a constant - and otherwise its name in snake case,
// pluralised.
func (v *vetter) tableOf(t types.Type) (string, bool) {
	named := namedOf(t)
	if named == nil {
		return "", false
	}
	obj, _, _ := types.LookupFieldOrMethod(types.NewPointer(named), true, named.Obj().Pkg(), "TableName")
	if fn, ok := obj.(*types.Func); ok {
		recv := namedOf(fn.Type().(*types.Signature).Recv().Type())
		if recv == nil {
			return "", false
		}
		name, ok := v.tableNames()[typeKey(recv)]
		return name, ok && name != ""
	}
	return inflectTable(named.Obj().Name()), true
}

// inflectTable mirrors the database package's inferTableName.
func inflectTable(typeName string) string {
	return inflection.Plural(support.ToSnakeCase(typeName))
}

// modelsForTable lists the module's models that map to a table.
func (v *vetter) modelsForTable(table string) []types.Type {
	if v.tables == nil {
		v.tables = map[string][]types.Type{}
		keys := make([]string, 0, len(v.ownTypes))
		for key := range v.ownTypes {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			t := v.ownTypes[key].Type()
			if !v.isModel(t) {
				continue
			}
			if name, ok := v.tableOf(t); ok {
				v.tables[name] = append(v.tables[name], t)
			}
		}
	}
	return v.tables[table]
}

// isModel reports whether a type reads as a model: a struct that embeds
// one of the database package's types, or has its own TableName.
func (v *vetter) isModel(t types.Type) bool {
	named := namedOf(t)
	if named == nil {
		return false
	}
	st, ok := named.Underlying().(*types.Struct)
	if !ok {
		return false
	}
	if _, ok := v.tableNames()[typeKey(named)]; ok {
		return true
	}
	for i := range st.NumFields() {
		field := st.Field(i)
		if !field.Embedded() {
			continue
		}
		if fn := namedOf(field.Type()); fn != nil && fn.Obj().Pkg() != nil && fn.Obj().Pkg().Path() == databasePath {
			return true
		}
	}
	return false
}

var (
	// builderColumnMethods name a column in their first argument.
	builderColumnMethods = []string{
		"Where", "OrWhere", "WhereIn", "WhereNotIn", "OrWhereIn", "WhereNull", "WhereNotNull",
		"WhereBetween", "OrderBy", "OrderByDesc", "Latest", "Oldest", "Value", "Pluck",
		"Sum", "Avg", "Max", "Min", "Increment", "Decrement",
	}
	// builderOpenMethods bring in names other than the table's columns -
	// another table's, a select alias - or hand the builder to code this
	// check cannot follow. A chain with one is left alone.
	builderOpenMethods = []string{
		"Table", "Join", "LeftJoin", "RightJoin", "CrossJoin",
		"Union", "UnionAll", "When", "Having", "HavingRaw",
	}
	// builderSelectMethods may name an alias - "count(*) AS clicks" - that
	// a later GroupBy or OrderBy uses as if it were a column.
	builderSelectMethods = []string{"Select", "AddSelect", "SelectRaw"}

	selectWord = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)
)

// selectAliases lists every word a chain's selects spell, any of which
// may be an alias; ok is false when one is not a constant.
func (w *walker) selectAliases(chain []*ast.CallExpr) (map[string]bool, bool) {
	aliases := map[string]bool{}
	for _, link := range chain {
		if lc, _ := w.callee(link); !slices.Contains(builderSelectMethods, lc.name) {
			continue
		}
		if link.Ellipsis.IsValid() {
			return nil, false
		}
		for _, arg := range link.Args {
			expr, ok := w.stringValue(arg)
			if !ok {
				return nil, false
			}
			for _, word := range selectWord.FindAllString(expr, -1) {
				aliases[word] = true
			}
		}
	}
	return aliases, true
}

// builderChain is the chain of query-builder calls ending in call, from
// the first; root is what the first is called on.
func (w *walker) builderChain(call *ast.CallExpr) (root ast.Expr, chain []*ast.CallExpr) {
	expr := ast.Expr(call)
	for {
		c, isCall := ast.Unparen(expr).(*ast.CallExpr)
		if !isCall {
			return expr, chain
		}
		callee, ok := w.callee(c)
		if !ok || callee.pkg != queryPath || callee.recv != "Builder" {
			return expr, chain
		}
		sel, ok := ast.Unparen(c.Fun).(*ast.SelectorExpr)
		if !ok {
			return expr, chain
		}
		chain = append([]*ast.CallExpr{c}, chain...)
		expr = sel.X
	}
}

// builderCall checks the columns of a query-builder chain started on a
// table a model maps to: db.Table("checks").Where("created_at", ...).
func (w *walker) builderCall(call *ast.CallExpr, c callee) {
	if c.pkg != queryPath || c.recv != "Builder" || w.handled[call] {
		return
	}
	root, chain := w.builderChain(call)
	for _, link := range chain {
		w.handled[link] = true
	}

	var tableArg ast.Expr
	if rootCall, ok := ast.Unparen(root).(*ast.CallExpr); ok {
		if rc, ok := w.callee(rootCall); ok && (rc.is(facadeDBPath, "", "Table") || rc.is(databasePath, "Manager", "Table")) && len(rootCall.Args) > 0 {
			tableArg = rootCall.Args[0]
		}
	}
	if tableArg == nil && len(chain) > 0 {
		if first, _ := w.callee(chain[0]); first.name == "Table" && len(chain[0].Args) == 1 {
			tableArg = chain[0].Args[0]
			chain = chain[1:]
		}
	}
	if tableArg == nil {
		return
	}

	table, models := w.tableModels(tableArg)
	if len(models) == 0 {
		return
	}
	for _, link := range chain {
		if lc, _ := w.callee(link); slices.Contains(builderOpenMethods, lc.name) {
			return
		}
	}
	aliases, ok := w.selectAliases(chain)
	if !ok {
		return
	}
	w.builderColumns(chain, table, models, true, aliases)
}

// tableModels resolves a table argument - a constant, or a descriptor's
// TableName() - to the table and the models that map to it.
func (w *walker) tableModels(arg ast.Expr) (string, []types.Type) {
	if table, ok := w.stringValue(arg); ok {
		if strings.ContainsAny(table, " .") {
			return "", nil // aliased or schema-qualified
		}
		return table, w.v.modelsForTable(table)
	}
	call, ok := ast.Unparen(arg).(*ast.CallExpr)
	if !ok {
		return "", nil
	}
	c, ok := w.callee(call)
	if !ok || !c.is(databasePath, "Table", "TableName") {
		return "", nil
	}
	// The method is promoted from the descriptor's embedded Table[T]:
	// its own receiver, as instantiated, carries T.
	sel, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr)
	if !ok {
		return "", nil
	}
	selection, ok := w.pkg.TypesInfo.Selections[sel]
	if !ok {
		return "", nil
	}
	recv := namedOf(selection.Obj().Type().(*types.Signature).Recv().Type())
	if recv == nil || recv.TypeArgs().Len() != 1 {
		return "", nil
	}
	t := recv.TypeArgs().At(0)
	if _, isParam := t.(*types.TypeParam); isParam {
		return "", nil
	}
	table, ok := w.v.tableOf(t)
	if !ok {
		return "", nil
	}
	return table, []types.Type{t}
}

// builderColumns checks the column arguments of a chain's calls against
// the models' columns. A name qualified with the table is checked too; a
// name qualified with anything else, or that is not a plain name, is not.
func (w *walker) builderColumns(chain []*ast.CallExpr, table string, models []types.Type, unqualified bool, aliases map[string]bool) {
	var names []string
	columns := map[string]bool{}
	for _, t := range models {
		m := w.v.modelOf(t)
		if m == nil {
			return
		}
		names = append(names, m.name)
		for column := range m.columns {
			columns[column] = true
		}
	}

	check := func(arg ast.Expr) {
		name, ok := w.stringValue(arg)
		if !ok {
			return
		}
		column := name
		if qualifier, rest, found := strings.Cut(name, "."); found {
			if qualifier != table || table == "" {
				return
			}
			column = rest
		} else if !unqualified {
			return
		}
		if !plainColumn.MatchString(column) || columns[column] || aliases[name] {
			return
		}
		w.v.report(w.pos(arg), "column", "table %q (%s) has no column %q", table, strings.Join(names, ", "), column)
	}

	for _, link := range chain {
		lc, _ := w.callee(link)
		switch {
		case lc.name == "GroupBy":
			for _, arg := range link.Args {
				check(arg)
			}
		case lc.name == "WhereColumn" && len(link.Args) == 3:
			check(link.Args[0])
			check(link.Args[2])
		case slices.Contains(builderColumnMethods, lc.name) && len(link.Args) > 0:
			check(link.Args[0])
		}
	}
}

// whereHasClosure checks the columns a WhereHas callback names against
// the related model: the builder it receives queries the related table.
// For a pivot or through relation the table is joined to another, so
// only names qualified with the related table are checked.
func (w *walker) whereHasClosure(call *ast.CallExpr, c callee) {
	if len(call.Args) < 2 {
		return
	}
	path, ok := w.stringValue(call.Args[0])
	if !ok {
		return
	}
	lit, ok := ast.Unparen(call.Args[1]).(*ast.FuncLit)
	if !ok || len(lit.Type.Params.List) != 1 || len(lit.Type.Params.List[0].Names) != 1 {
		return
	}
	param := w.pkg.TypesInfo.Defs[lit.Type.Params.List[0].Names[0]]
	if param == nil {
		return
	}

	current := w.modelArg(call, c)
	var parent, related types.Type
	var kind string
	for _, name := range strings.Split(path, ".") {
		m := w.v.modelOf(current)
		if m == nil {
			return
		}
		next, ok := m.relations[name]
		if !ok || next == nil {
			return
		}
		kind = relationKind(m.relTags[name])
		parent, current = current, next
	}
	related = current
	if related == nil {
		return
	}
	table, ok := w.v.tableOf(related)
	if !ok {
		return
	}
	if parentTable, ok := w.v.tableOf(parent); !ok || parentTable == table {
		return // self-referential: the inner table is aliased
	}

	// Every use of the builder has to be the start of a chain of
	// builder calls this check can read.
	uses := 0
	ast.Inspect(lit.Body, func(n ast.Node) bool {
		if ident, ok := n.(*ast.Ident); ok && w.pkg.TypesInfo.Uses[ident] == param {
			uses++
		}
		return true
	})
	var chains [][]*ast.CallExpr
	ast.Inspect(lit.Body, func(n ast.Node) bool {
		inner, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		root, chain := w.builderChain(inner)
		ident, ok := ast.Unparen(root).(*ast.Ident)
		if !ok || len(chain) == 0 || w.pkg.TypesInfo.Uses[ident] != param {
			return true
		}
		chains = append(chains, chain)
		return false
	})
	if uses != len(chains) {
		return
	}
	aliases := map[string]bool{}
	for _, chain := range chains {
		for _, link := range chain {
			if lc, _ := w.callee(link); slices.Contains(builderOpenMethods, lc.name) {
				return
			}
		}
		more, ok := w.selectAliases(chain)
		if !ok {
			return
		}
		for alias := range more {
			aliases[alias] = true
		}
	}

	unqualified := kind == "hasOne" || kind == "hasMany" || kind == "belongsTo" || kind == "morphOne" || kind == "morphMany"
	for _, chain := range chains {
		w.builderColumns(chain, table, []types.Type{related}, unqualified, aliases)
	}
}

// relationKind is a rel tag's kind: "hasMany" of "hasMany,fk:owner_id".
func relationKind(tag string) string {
	kind, _, _ := strings.Cut(tag, ",")
	return strings.TrimSpace(kind)
}

// checkRelationTags checks the keys each relation of the module's models
// joins on, as the database package reads them when it loads one: a key
// that is not a column of the model it belongs to fails every load.
func (v *vetter) checkRelationTags() {
	keys := make([]string, 0, len(v.ownTypes))
	for key := range v.ownTypes {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		t := v.ownTypes[key].Type()
		st, ok := t.Underlying().(*types.Struct)
		if !ok {
			continue
		}
		owner := v.modelOf(t)
		v.relationTagsIn(t, st, owner, map[*types.Struct]bool{})
	}
}

func (v *vetter) relationTagsIn(declaring types.Type, st *types.Struct, owner *model, seen map[*types.Struct]bool) {
	if seen[st] {
		return
	}
	seen[st] = true
	for i := range st.NumFields() {
		field := st.Field(i)
		if !field.Exported() {
			continue
		}
		tag := reflect.StructTag(st.Tag(i)).Get("rel")
		if embedded, ok := embeddedStruct(field); ok && tag == "" {
			v.relationTagsIn(field.Type(), embedded, owner, seen)
			continue
		}
		if tag == "" {
			continue
		}
		v.relationTag(declaring, field, tag, owner)
	}
}

// relationTag mirrors the database package's parseRelation and the
// loaders' key lookups for one relation field.
func (v *vetter) relationTag(declaring types.Type, field *types.Var, tag string, owner *model) {
	named := namedOf(declaring)
	if named == nil || owner == nil {
		return
	}
	pos := v.fset.Position(field.Pos())
	parts := strings.Split(tag, ",")
	kind := strings.TrimSpace(parts[0])

	relatedType := relatedModel(field.Type())
	related := v.modelOf(relatedType)
	relatedName := ""
	if rn := namedOf(relatedType); rn != nil {
		relatedName = rn.Obj().Name()
	}

	options := map[string]string{}
	for _, opt := range parts[1:] {
		key, value, found := strings.Cut(strings.TrimSpace(opt), ":")
		if !found || value == "" {
			return // malformed: the database package reports it at boot
		}
		options[key] = value
	}
	option := func(key, fallback string) string {
		if value, ok := options[key]; ok {
			return value
		}
		return fallback
	}

	parentKey := support.ToSnakeCase(named.Obj().Name()) + "_id"
	ownerKey := option("ok", "id")
	where := named.Obj().Name() + "." + field.Name()

	need := func(m *model, role, column string) {
		if m == nil || m.columns[column] {
			return
		}
		v.report(pos, "relation", "%s: %s %q is not a column of %s", where, role, column, m.name)
	}

	switch kind {
	case "hasOne", "hasMany":
		need(owner, "owner key", ownerKey)
		need(related, "foreign key", option("fk", parentKey))
	case "morphOne", "morphMany":
		need(owner, "owner key", ownerKey)
		if as, ok := options["as"]; ok {
			need(related, "foreign key", as+"_id")
		}
	case "morphTo":
		as, ok := options["as"]
		if !ok {
			return
		}
		var missing []string
		for _, column := range []string{as + "_type", as + "_id"} {
			if !owner.columns[column] {
				missing = append(missing, column)
			}
		}
		if len(missing) > 0 {
			v.report(pos, "relation", "%s: morphTo needs %s columns on %s", where, strings.Join(quoteAll(missing), " and "), owner.name)
		}
	case "belongsTo":
		need(owner, "foreign key", option("fk", support.ToSnakeCase(field.Name())+"_id"))
		need(related, "owner key", ownerKey)
	case "belongsToMany", "morphToMany":
		need(owner, "owner key", ownerKey)
		need(related, "owner key", ownerKey)
		pivot := options["pivot"]
		if pivot == "" && kind == "belongsToMany" && relatedName != "" {
			names := []string{support.ToSnakeCase(named.Obj().Name()), support.ToSnakeCase(relatedName)}
			sort.Strings(names)
			pivot = names[0] + "_" + names[1]
		}
		if pivot == "" && kind == "morphToMany" {
			if as, ok := options["as"]; ok {
				pivot = as + "s"
			}
		}
		if pivot != "" && v.pivots != nil && !v.pivots.open && !v.pivots.created[pivot] {
			v.report(pos, "relation", "%s: pivot table %q is not created by any migration", where, pivot)
		}
	case "hasOneThrough", "hasManyThrough":
		need(owner, "owner key", ownerKey)
		if through, ok := options["through"]; ok {
			need(related, "second key", option("sk", inflection.Singular(through)+"_id"))
		}
	}
}

// pivotIndex is the tables the module's migrations create.
type pivotIndex struct {
	created map[string]bool
	open    bool // a table is created under a name, or by SQL, out of sight
}

// schemaCall records a table a migration creates or renames to, and SQL
// run as text, which may create one this check cannot see.
func (w *walker) schemaCall(call *ast.CallExpr, c callee) {
	v := w.v
	raw := (c.pkg == "database/sql" || strings.HasPrefix(c.pkg, frameworkPath+"/")) &&
		slices.Contains([]string{"Exec", "ExecContext", "Statement", "Raw"}, c.name)
	if raw {
		if v.pivots != nil {
			v.pivots.open = true
		} else {
			v.rawSQL = true
		}
		return
	}
	if c.pkg != schemaPath || c.recv != "Builder" || (c.name != "Create" && c.name != "Rename") {
		return
	}
	if v.pivots == nil {
		v.pivots = &pivotIndex{created: map[string]bool{}, open: v.rawSQL}
	}
	i := 0
	if c.name == "Rename" {
		i = 1
	}
	if i >= len(call.Args) {
		return
	}
	table, ok := w.stringValue(call.Args[i])
	if !ok {
		v.pivots.open = true
		return
	}
	v.pivots.created[table] = true
}
