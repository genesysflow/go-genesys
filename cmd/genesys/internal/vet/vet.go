// Package vet finds the string-named references a Genesys application
// makes - route names and parameters, view, partial and component names,
// relation and column names, config keys and sections, a guard's or a
// binding's route parameter, schedule literals, event names and console
// options - that do not name anything, before the request, the job or
// the command that follows them does.
//
// It reports only what it can prove: a name built at run time, a model
// known only as a type parameter or a router whose prefix it cannot see
// is left alone, never guessed at. A line ending in, or following,
//
//	//genesys:vet-ignore
//
// is not reported.
package vet

import (
	"errors"
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/types/typeutil"
)

const (
	frameworkPath = "github.com/genesysflow/go-genesys"
	httpPath      = frameworkPath + "/http"
	databasePath  = frameworkPath + "/database"
	authPath      = frameworkPath + "/auth"
	viewPath      = frameworkPath + "/view"
	configPath    = frameworkPath + "/config"
	contractsPath = frameworkPath + "/contracts"
	queryPath     = frameworkPath + "/query"
	eventsPath    = frameworkPath + "/events"
	schedulePath  = frameworkPath + "/schedule"
	cliPath       = frameworkPath + "/console/cli"
	schemaPath    = databasePath + "/schema"

	facadeConfigPath = frameworkPath + "/facades/config"
	facadeRoutePath  = frameworkPath + "/facades/route"
	facadeEventPath  = frameworkPath + "/facades/event"
	facadeDBPath     = frameworkPath + "/facades/db"
)

// IgnoreDirective silences a finding on its line or the line after it.
const IgnoreDirective = "//genesys:vet-ignore"

// Finding is one reference that names nothing.
type Finding struct {
	Pos     token.Position
	Check   string
	Message string
}

func (f Finding) String() string {
	return fmt.Sprintf("%s: %s (%s)", f.Pos, f.Message, f.Check)
}

// Report is what a run found, and the checks it could not make
// conclusively and so did not.
type Report struct {
	Findings []Finding
	Skipped  []string
}

// ErrLoad is returned when the application does not type-check, or its
// dependencies cannot be resolved: its references cannot be resolved
// until it does.
var ErrLoad = errors.New("vet: the application does not compile")

// Run checks the main module's packages matching patterns ("./..." when
// none), loaded from dir.
func Run(dir string, env []string, patterns ...string) (*Report, error) {
	if len(patterns) == 0 {
		patterns = []string{"./..."}
	}
	pkgs, err := load(dir, env, patterns)
	if err != nil {
		return nil, err
	}

	var own []*packages.Package
	moduleDir := ""
	for _, pkg := range pkgs {
		if pkg.Module == nil || !pkg.Module.Main {
			continue
		}
		own = append(own, pkg)
		moduleDir = pkg.Module.Dir
	}
	if len(own) == 0 {
		return &Report{}, nil
	}
	root := applicationRoot(dir, moduleDir)
	base, err := filepath.Abs(dir)
	if err != nil {
		base = ""
	}

	v := newVetter(root, base)
	v.loadProject()
	for _, pkg := range own {
		v.index(pkg)
	}
	v.indexDependencies(pkgs)
	for _, pkg := range own {
		v.collect(pkg)
	}
	v.check()

	report := &Report{Skipped: v.skipped}
	seen := map[string]bool{}
	for _, f := range v.findings {
		if v.ignored(f.Pos) {
			continue
		}
		// Paths are printed relative to where vet ran, as the docs show
		// them; the ignore lookup above needs them as loaded.
		f.Pos.Filename = v.relPath(f.Pos.Filename)
		key := f.String()
		if seen[key] {
			continue
		}
		seen[key] = true
		report.Findings = append(report.Findings, f)
	}
	slices.SortFunc(report.Findings, func(a, b Finding) int {
		if c := strings.Compare(a.Pos.Filename, b.Pos.Filename); c != 0 {
			return c
		}
		return a.Pos.Line - b.Pos.Line
	})
	return report, nil
}

// applicationRoot is the directory holding config/ and resources/: the
// one vet runs in when it has either, as an application inside a larger
// module does, and otherwise the module's.
func applicationRoot(dir, moduleDir string) string {
	if abs, err := filepath.Abs(dir); err == nil {
		for _, marker := range []string{"config", "resources"} {
			if info, err := os.Stat(filepath.Join(abs, marker)); err == nil && info.IsDir() {
				return abs
			}
		}
	}
	return moduleDir
}

type vetter struct {
	root     string
	base     string // the directory vet ran in, which paths are printed relative to
	findings []Finding
	skipped  []string

	// ignoredLines holds file:line pairs a directive covers.
	ignoredLines map[string]bool

	models map[types.Type]*model

	// What the index pass read from every package before the walk.
	funcs       map[string]*funcSource // by funcKey
	localFuncs  map[types.Object]string
	refs        map[string]int // references to each function, by funcKey
	ownTypes    map[string]*types.TypeName
	ownPkgs     map[string]*packages.Package
	eventNames  map[string]bool
	descriptors map[string]string // pkgpath.Var.Field -> the name a descriptor field holds
	eventsOpen  string            // why the event names are incomplete, if they are
	fset        *token.FileSet
	tables      map[string][]types.Type
	modelTables map[string]string // TableName() by model, "" when not a constant
	pivots      *pivotIndex
	rawSQL      bool

	// Route names: those declared, those used.
	declaredRoutes []routeDecl
	routeNamesOpen string // why the declared set is incomplete, if it is
	routeUses      []routeUse

	// Handlers by the routes they serve, and what they bind.
	handlers     map[string][]handlerRoute
	handlerRefs  map[string]int
	binds        []bindUse
	guardHelpers []guardHelperUse

	views       *viewIndex
	config      *configIndex
	configSets  map[string]bool
	configOpen  bool // a key is Set at run time, under a name vet cannot read
	configUses  []use
	sections    []sectionUse
	viewUses    []use
	components  []use
	includes    []use
	authorizers []authorizeUse
	listens     []use
	commands    []commandUse
	schedules   []scheduleUse

	// Validation rules named, and the names the module registers.
	ruleUses        []ruleUse
	registeredRules map[string]bool
	rulesOpen       string // why the registered names are incomplete, if they are

	// Gate abilities checked by name, and the policies and abilities
	// registered.
	abilityUses      []abilityUse
	policies         []policyBinding
	definedAbilities map[string]bool
	abilitiesOpen    string // why the defined abilities are incomplete, if they are

	// Form request types by where they are validated: the enclosing
	// function keys of each http.ValidateRequest[T] call.
	formSites map[string][][]string
	formNames map[string]string
	formsOpen bool // a ValidateRequest whose type vet cannot name
}

func newVetter(root, base string) *vetter {
	return &vetter{
		root:         root,
		base:         base,
		models:       map[types.Type]*model{},
		ignoredLines: map[string]bool{},
		funcs:        map[string]*funcSource{},
		localFuncs:   map[types.Object]string{},
		refs:         map[string]int{},
		ownTypes:     map[string]*types.TypeName{},
		ownPkgs:      map[string]*packages.Package{},
		eventNames:   map[string]bool{},
		descriptors:  map[string]string{},
		handlers:     map[string][]handlerRoute{},
		handlerRefs:  map[string]int{},
		configSets:   map[string]bool{},

		registeredRules:  map[string]bool{},
		definedAbilities: map[string]bool{},
		formSites:        map[string][][]string{},
		formNames:        map[string]string{},
	}
}

// relPath is a path as printed: relative to the directory vet ran in.
func (v *vetter) relPath(path string) string {
	if v.base == "" || !filepath.IsAbs(path) {
		return path
	}
	if rel, err := filepath.Rel(v.base, path); err == nil {
		return rel
	}
	return path
}

// where is a position as a message quotes it.
func (v *vetter) where(pos token.Position) string {
	pos.Filename = v.relPath(pos.Filename)
	return pos.String()
}

type use struct {
	pos  token.Position
	name string
}

func (v *vetter) report(pos token.Position, check, format string, args ...any) {
	v.findings = append(v.findings, Finding{Pos: pos, Check: check, Message: fmt.Sprintf(format, args...)})
}

func (v *vetter) skip(format string, args ...any) {
	v.skipped = append(v.skipped, fmt.Sprintf(format, args...))
}

func (v *vetter) ignored(pos token.Position) bool {
	return v.ignoredLines[fmt.Sprintf("%s:%d", pos.Filename, pos.Line)]
}

func (v *vetter) ignoreLine(filename string, line int) {
	v.ignoredLines[fmt.Sprintf("%s:%d", filename, line)] = true
	v.ignoredLines[fmt.Sprintf("%s:%d", filename, line+1)] = true
}

// collect walks a package, recording what each check needs.
func (v *vetter) collect(pkg *packages.Package) {
	for _, file := range pkg.Syntax {
		for _, group := range file.Comments {
			for _, comment := range group.List {
				if strings.HasPrefix(comment.Text, IgnoreDirective) {
					pos := pkg.Fset.Position(comment.Pos())
					v.ignoreLine(pos.Filename, pos.Line)
				}
			}
		}

		w := &walker{v: v, pkg: pkg, handled: map[*ast.CallExpr]bool{}}
		w.walk(file, scope{namesKnown: true, pathKnown: true})
	}
}

// walker visits one file, carrying the lexical route-group scope and the
// nodes enclosing the one it is at.
type walker struct {
	v       *vetter
	pkg     *packages.Package
	stack   []ast.Node
	handled map[*ast.CallExpr]bool // query-builder calls already read as part of a chain
}

// enclosing lists the keys of the functions around the current node,
// innermost first.
func (w *walker) enclosing() []string {
	var keys []string
	for i := len(w.stack) - 1; i >= 0; i-- {
		switch n := w.stack[i].(type) {
		case *ast.FuncLit:
			keys = append(keys, litKey(n))
		case *ast.FuncDecl:
			if fn, ok := w.pkg.TypesInfo.Defs[n.Name].(*types.Func); ok {
				keys = append(keys, fn.FullName())
			}
		}
	}
	return keys
}

// outermost is the key of the top-level declaration the current node is
// in: two routes declared in it sit under the same group prefixes.
func (w *walker) outermost() string {
	keys := w.enclosing()
	if len(keys) == 0 {
		return ""
	}
	return keys[len(keys)-1]
}

// scope is what the enclosing route groups add to a route declared
// inside them: a name prefix and a path prefix, each known only when
// every group on the way spelled it out as a constant.
type scope struct {
	namePrefix, pathPrefix string
	namesKnown, pathKnown  bool
}

func (w *walker) pos(node ast.Node) token.Position {
	return w.pkg.Fset.Position(node.Pos())
}

// stringValue is the constant string an expression evaluates to, or the
// name a generated descriptor's field holds: models.Posts.Author.
func (w *walker) stringValue(expr ast.Expr) (string, bool) {
	tv, ok := w.pkg.TypesInfo.Types[expr]
	if ok && tv.Value != nil && tv.Value.Kind() == constant.String {
		return constant.StringVal(tv.Value), true
	}
	if w.v == nil {
		return "", false
	}
	sel, ok := ast.Unparen(expr).(*ast.SelectorExpr)
	if !ok {
		return "", false
	}
	var ident *ast.Ident
	switch x := ast.Unparen(sel.X).(type) {
	case *ast.Ident:
		ident = x
	case *ast.SelectorExpr:
		ident = x.Sel
	default:
		return "", false
	}
	obj, ok := w.pkg.TypesInfo.Uses[ident].(*types.Var)
	if !ok || obj.Pkg() == nil || obj.Parent() != obj.Pkg().Scope() {
		return "", false
	}
	value, ok := w.v.descriptors[obj.Pkg().Path()+"."+obj.Name()+"."+sel.Sel.Name]
	return value, ok
}

// callee identifies a call's function: its package, the receiver's type
// name for a method ("" for a function) and its name.
type callee struct {
	pkg, recv, name string
	fn              *types.Func
}

func (w *walker) callee(call *ast.CallExpr) (callee, bool) {
	fn, ok := typeutil.Callee(w.pkg.TypesInfo, call).(*types.Func)
	if !ok || fn.Pkg() == nil {
		return callee{}, false
	}
	c := callee{pkg: fn.Pkg().Path(), name: fn.Name(), fn: fn}
	if sig, ok := fn.Type().(*types.Signature); ok && sig.Recv() != nil {
		if named := namedOf(sig.Recv().Type()); named != nil {
			c.recv = named.Obj().Name()
		}
	}
	return c, true
}

func (c callee) is(pkg, recv string, names ...string) bool {
	return c.pkg == pkg && c.recv == recv && slices.Contains(names, c.name)
}

func namedOf(t types.Type) *types.Named {
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	named, _ := t.(*types.Named)
	return named
}

func (w *walker) walk(node ast.Node, s scope) {
	ast.Inspect(node, func(n ast.Node) bool {
		if n == nil {
			w.stack = w.stack[:len(w.stack)-1]
			return true
		}
		descend := w.visitNode(n, s)
		if descend {
			w.stack = append(w.stack, n)
		}
		return descend
	})
}

// visitNode reads one node, and reports whether to walk its children.
func (w *walker) visitNode(n ast.Node, s scope) bool {
	if lit, ok := n.(*ast.CompositeLit); ok {
		w.compositeLit(lit)
		w.rulesMap(lit)
		return true
	}
	if st, ok := n.(*ast.StructType); ok {
		w.structTags(st)
		return true
	}
	call, ok := n.(*ast.CallExpr)
	if !ok {
		return true
	}
	c, ok := w.callee(call)
	if !ok {
		return true
	}

	// A route group: walk its routes with the group's prefixes.
	if fnLit, inner, ok := w.group(call, c, s); ok {
		w.stack = append(w.stack, call)
		if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
			w.walk(sel.X, s)
		}
		for _, arg := range call.Args {
			if arg != fnLit {
				w.walk(arg, s)
			}
		}
		w.stack = append(w.stack, fnLit)
		w.walk(fnLit.Body, inner)
		w.stack = w.stack[:len(w.stack)-2]
		return false
	}

	if w.ruleCall(call, c) || w.abilityCall(call, c) {
		return true
	}
	w.visit(call, c, s)
	return true
}

// group recognises Router.Group(prefix, fn) and registrar.Group(fn),
// returning the function literal and the scope inside it.
func (w *walker) group(call *ast.CallExpr, c callee, s scope) (*ast.FuncLit, scope, bool) {
	switch {
	case c.is(httpPath, "Router", "Group") && len(call.Args) >= 2:
		fnLit, ok := call.Args[1].(*ast.FuncLit)
		if !ok {
			return nil, s, false
		}
		inner := s
		if prefix, ok := w.stringValue(call.Args[0]); ok {
			inner.pathPrefix += prefix
		} else {
			inner.pathKnown = false
		}
		return fnLit, inner, true

	case c.is(httpPath, "RouteRegistrar", "Group") && len(call.Args) == 1:
		fnLit, ok := call.Args[0].(*ast.FuncLit)
		if !ok {
			return nil, s, false
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return nil, s, false
		}
		return fnLit, w.registrarScope(sel.X, s), true
	}
	return nil, s, false
}

// registrarScope reads the Prefix and Name calls of a registrar chain -
// r.Prefix("/api").Name("api.").Middleware(...) - into the scope.
func (w *walker) registrarScope(expr ast.Expr, s scope) scope {
	var chain []*ast.CallExpr
	for {
		call, ok := expr.(*ast.CallExpr)
		if !ok {
			break
		}
		c, ok := w.callee(call)
		if !ok || !(c.is(httpPath, "Router", "Prefix", "Name", "Middleware") ||
			c.is(httpPath, "RouteRegistrar", "Prefix", "Name", "Middleware")) {
			break
		}
		chain = append(chain, call)
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			break
		}
		expr = sel.X
	}
	if _, isCall := expr.(*ast.CallExpr); isCall {
		// The chain starts somewhere this walk cannot read.
		s.namesKnown, s.pathKnown = false, false
	}

	for i := len(chain) - 1; i >= 0; i-- {
		call := chain[i]
		c, _ := w.callee(call)
		switch c.name {
		case "Prefix":
			if prefix, ok := w.stringValue(call.Args[0]); ok {
				s.pathPrefix += prefix
			} else {
				s.pathKnown = false
			}
		case "Name":
			if prefix, ok := w.stringValue(call.Args[0]); ok {
				s.namePrefix += prefix
			} else {
				s.namesKnown = false
			}
		}
	}
	return s
}

var routeMethods = []string{
	"Get", "Post", "Put", "Patch", "Delete", "Options", "Head",
	"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS", "HEAD", "Any",
}

// visit records what one call means for the checks.
func (w *walker) visit(call *ast.CallExpr, c callee, s scope) {
	v := w.v
	arg := func(i int) (string, bool) {
		if i >= len(call.Args) {
			return "", false
		}
		return w.stringValue(call.Args[i])
	}

	switch {
	// Route names declared.
	case c.is(httpPath, "Route", "Name"):
		name, ok := arg(0)
		if !ok || !s.namesKnown {
			if v.routeNamesOpen == "" {
				v.routeNamesOpen = fmt.Sprintf("%s names a route with a value known only at run time", v.where(w.pos(call)))
			}
			return
		}
		decl := routeDecl{name: s.namePrefix + name, pos: w.pos(call.Args[0]), group: w.outermost()}
		decl.path, decl.pathKnown = w.namedRoutePath(call, s)
		v.declaredRoutes = append(v.declaredRoutes, decl)

	case c.is(httpPath, "Router", "Resource", "APIResource", "ResourceParam", "APIResourceParam"):
		name, ok := arg(0)
		if !ok || !s.namesKnown {
			if v.routeNamesOpen == "" {
				v.routeNamesOpen = fmt.Sprintf("%s declares a resource named at run time", v.where(w.pos(call)))
			}
			return
		}
		// Resource names the model's parameter :id; ResourceParam names
		// it with its second argument, which a variable leaves unknown.
		member, memberKnown := "/:id", true
		if strings.HasSuffix(c.name, "Param") {
			param, known := arg(1)
			member, memberKnown = "/{"+param+"}", known
		}
		type resourceAction struct {
			action, path string
			known        bool
		}
		actions := []resourceAction{
			{"index", "", true}, {"store", "", true},
			{"show", member, memberKnown}, {"update", member, memberKnown},
			{"update.patch", member, memberKnown}, {"destroy", member, memberKnown},
		}
		if c.name == "Resource" || c.name == "ResourceParam" {
			actions = append(actions, resourceAction{"create", "/create", true}, resourceAction{"edit", member + "/edit", memberKnown})
		}
		for _, a := range actions {
			v.declaredRoutes = append(v.declaredRoutes, routeDecl{
				name:      s.namePrefix + name + "." + a.action,
				path:      s.pathPrefix + "/" + name + a.path,
				pathKnown: s.pathKnown && a.known,
				pos:       w.pos(call.Args[0]),
				group:     w.outermost(),
			})
		}

	// Route names used, and the parameters given for them.
	case c.is(httpPath, "Context", "RedirectToRoute", "URLFor"),
		c.is(httpPath, "Response", "RedirectRoute"),
		c.is(contractsPath, "Response", "RedirectRoute"),
		c.is(httpPath, "Context", "SignedURL", "TemporarySignedURL"),
		c.is(httpPath, "Router", "URLFor", "URL", "SignedURL", "TemporarySignedURL"),
		c.is(facadeRoutePath, "", "URL", "URLFor", "SignedURL", "TemporarySignedURL"):
		if name, ok := arg(0); ok {
			u := routeUse{use: use{w.pos(call.Args[0]), name}}
			params := 1
			if c.name == "TemporarySignedURL" {
				params = 2 // after the lifetime
			}
			u.params, u.paramsKnown = w.routeParams(call, params)
			v.routeUses = append(v.routeUses, u)
		}
	case c.is(httpPath, "Router", "NamedRoute"), c.is(facadeRoutePath, "", "Has"):
		if name, ok := arg(0); ok && c.name == "NamedRoute" {
			v.routeUses = append(v.routeUses, routeUse{use: use{w.pos(call.Args[0]), name}})
		}

	// Views.
	case c.is(httpPath, "Context", "View"),
		c.is(viewPath, "Manager", "RenderString", "SetLayout"):
		if name, ok := arg(0); ok {
			v.viewUses = append(v.viewUses, use{w.pos(call.Args[0]), name})
		}
	case c.is(httpPath, "Context", "ViewIn"),
		c.is(viewPath, "Manager", "Render", "RenderStringIn"):
		for _, i := range []int{0, 1} {
			if name, ok := arg(i); ok && name != "" {
				v.viewUses = append(v.viewUses, use{w.pos(call.Args[i]), name})
			}
		}
	case c.is(viewPath, "Manager", "RenderIn"):
		for _, i := range []int{1, 2} {
			if name, ok := arg(i); ok && name != "" {
				v.viewUses = append(v.viewUses, use{w.pos(call.Args[i]), name})
			}
		}

	// Config keys.
	case c.is(contractsPath, "Config", configGetters...),
		c.is(configPath, "Config", configGetters...),
		c.is(facadeConfigPath, "", configGetters...):
		if key, ok := arg(0); ok {
			v.configUses = append(v.configUses, use{w.pos(call.Args[0]), key})
		}
	case c.is(contractsPath, "Config", "Set", "Merge"), c.is(configPath, "Config", "Set", "Merge"):
		key, ok := arg(0)
		if !ok || c.name == "Merge" {
			v.configOpen = true
			return
		}
		v.configSets[key] = true
	case c.is(configPath, "", "Section", "MustSection"):
		if key, ok := arg(1); ok {
			v.configUses = append(v.configUses, use{w.pos(call.Args[1]), key})
			v.sections = append(v.sections, sectionUse{use: use{w.pos(call.Args[1]), key}, typ: w.typeArg(call, c, 0)})
		}
	case c.is(configPath, "", "Bind"):
		if key, ok := arg(0); ok {
			v.configUses = append(v.configUses, use{w.pos(call.Args[0]), key})
			v.sections = append(v.sections, sectionUse{use: use{w.pos(call.Args[0]), key}, typ: w.typeArg(call, c, 0)})
		}

	// A route's own guard, and the handler it runs.
	case c.is(httpPath, "Router", routeMethods...):
		w.routeGuards(call, call.Args, s)
		w.routeHandler(call, s)
	case c.is(httpPath, "Route", "Middleware"):
		if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
			if route, ok := sel.X.(*ast.CallExpr); ok {
				if rc, ok := w.callee(route); ok && rc.is(httpPath, "Router", routeMethods...) {
					w.routeGuards(route, append(route.Args[:len(route.Args):len(route.Args)], call.Args...), s)
				}
			}
		}
	case c.is(authPath, "", "Authorize"):
		if len(call.Args) >= 3 {
			w.column(call.Args[2], w.typeArg(call, c, 1))
		}

	// A model bound from a route parameter.
	case c.is(httpPath, "", "BindModel", "BindModelBy"):
		if param, ok := arg(1); ok {
			form, _ := w.enclosingForm()
			v.binds = append(v.binds, bindUse{pos: w.pos(call.Args[1]), param: param, fn: "http." + c.name, chain: w.enclosing(), form: form})
		}
		if c.name == "BindModelBy" && len(call.Args) >= 3 {
			w.column(call.Args[2], w.typeArg(call, c, 0))
		}
	case c.is(httpPath, "Context", "Param", "ParamInt"):
		// A route parameter read by name: the parameter must be one of
		// the route's, or the read is always "".
		if param, ok := arg(0); ok {
			form, _ := w.enclosingForm()
			v.binds = append(v.binds, bindUse{pos: w.pos(call.Args[0]), param: param, fn: "ctx." + c.name, verb: "reads", chain: w.enclosing(), form: form})
		}
	case c.is(httpPath, "", "ValidateRequest"):
		// Where a form request is validated: its methods run under the
		// routes the handler serves.
		if t := w.typeArg(call, c, 0); t != nil {
			key, name := types.TypeString(deref(t), nil), types.TypeString(deref(t), relativeToPackage)
			v.formSites[key] = append(v.formSites[key], w.enclosing())
			v.formNames[key] = name
		} else {
			v.formsOpen = true
		}
	case c.is(authPath, "", "AuthorizedModel"):
		// The model auth.Authorize bound, or BindModel's when it did not:
		// the parameter and the column are checked as BindModel's are.
		if param, ok := arg(1); ok {
			v.binds = append(v.binds, bindUse{pos: w.pos(call.Args[1]), param: param, fn: "auth.AuthorizedModel", chain: w.enclosing()})
		}
		if len(call.Args) >= 3 {
			w.column(call.Args[2], w.typeArg(call, c, 0))
		}

	// Event names listened for.
	case c.is(eventsPath, "Dispatcher", "Listen"), c.is(facadeEventPath, "", "Listen"):
		if name, ok := arg(0); ok {
			v.listens = append(v.listens, use{w.pos(call.Args[0]), name})
		}
	case c.is(eventsPath, "", "ListenQueued"):
		if name, ok := arg(2); ok {
			v.listens = append(v.listens, use{w.pos(call.Args[2]), name})
		}

	// Schedule frequencies and windows.
	case c.is(schedulePath, "Event", scheduleMethods...):
		w.schedule(call, c)

	// Relations and columns, on a query or a load.
	default:
		w.modelCall(call, c)
		w.builderCall(call, c)
		w.schemaCall(call, c)
	}
}

var configGetters = []string{
	"Get", "GetString", "GetInt", "GetInt64", "GetBool", "GetFloat",
	"GetSlice", "GetMap", "GetStringSlice", "GetStringMap",
}

// check runs the checks that needed the whole module.
func (v *vetter) check() {
	v.checkRoutes()
	v.checkDuplicateRoutes()
	v.checkRouteParams()
	v.checkViews()
	v.checkComponents()
	v.checkLayout()
	v.checkConfig()
	v.checkSections()
	v.checkAuthorize()
	v.checkGuardHelpers()
	v.checkBinds()
	v.checkEvents()
	v.checkCommands()
	v.checkSchedules()
	v.checkRelationTags()
	v.checkRules()
	v.checkAbilities()
}

func (v *vetter) checkRoutes() {
	if v.routeNamesOpen != "" {
		if len(v.routeUses) > 0 {
			v.skip("route names: %s, so a name that looks undeclared may not be", v.routeNamesOpen)
		}
		return
	}
	for _, u := range v.routeUses {
		if !v.routeDeclared(u.name) {
			v.report(u.pos, "route", "route %q is not declared", u.name)
		}
	}
}

func (v *vetter) checkViews() {
	if len(v.viewUses) == 0 {
		return
	}
	if v.views == nil {
		v.skip("views: no views directory was found")
		return
	}
	for _, u := range v.viewUses {
		if !v.views.exists(u.name) {
			v.report(u.pos, "view", "view %q does not exist in %s", u.name, v.views.rel(v.root))
		}
	}
}

func (v *vetter) checkConfig() {
	if v.config == nil {
		return
	}
	for _, u := range v.configUses {
		if v.configSets[u.name] {
			continue
		}
		section, _, _ := strings.Cut(u.name, ".")
		file, ok := v.config.files[section]
		if !ok {
			continue // no such file: the value may come from elsewhere
		}
		if !v.config.has(u.name) {
			rel, _ := filepath.Rel(v.root, file)
			v.report(u.pos, "config", "config key %q is not in %s", u.name, rel)
		}
	}
}
