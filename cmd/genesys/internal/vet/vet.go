// Package vet finds the string-named references a Genesys application
// makes - route names, view names, relation and column names, config
// keys, a guard's route parameter - that do not name anything, before the
// request that follows them does.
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

	v := &vetter{root: root, models: map[types.Type]*model{}}
	v.loadProject()
	for _, pkg := range own {
		v.collect(pkg)
	}
	v.check()

	report := &Report{Skipped: v.skipped}
	seen := map[string]bool{}
	for _, f := range v.findings {
		key := f.String()
		if seen[key] || v.ignored(f.Pos) {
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
	findings []Finding
	skipped  []string

	// ignoredLines holds file:line pairs a directive covers.
	ignoredLines map[string]bool

	models map[types.Type]*model

	// Route names: those declared, those used.
	declaredRoutes []string
	routeNamesOpen string // why the declared set is incomplete, if it is
	routeUses      []use

	views       *viewIndex
	config      *configIndex
	configSets  map[string]bool
	configUses  []use
	viewUses    []use
	authorizers []authorizeUse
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

// collect walks a package, recording what each check needs.
func (v *vetter) collect(pkg *packages.Package) {
	if v.ignoredLines == nil {
		v.ignoredLines = map[string]bool{}
	}
	for _, file := range pkg.Syntax {
		for _, group := range file.Comments {
			for _, comment := range group.List {
				if strings.HasPrefix(comment.Text, IgnoreDirective) {
					pos := pkg.Fset.Position(comment.Pos())
					v.ignoredLines[fmt.Sprintf("%s:%d", pos.Filename, pos.Line)] = true
					v.ignoredLines[fmt.Sprintf("%s:%d", pos.Filename, pos.Line+1)] = true
				}
			}
		}

		w := &walker{v: v, pkg: pkg}
		w.walk(file, scope{namesKnown: true, pathKnown: true})
	}
}

// walker visits one file, carrying the lexical route-group scope.
type walker struct {
	v   *vetter
	pkg *packages.Package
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

// stringValue is the constant string an expression evaluates to.
func (w *walker) stringValue(expr ast.Expr) (string, bool) {
	tv, ok := w.pkg.TypesInfo.Types[expr]
	if !ok || tv.Value == nil || tv.Value.Kind() != constant.String {
		return "", false
	}
	return constant.StringVal(tv.Value), true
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
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
				w.walk(sel.X, s)
			}
			for _, arg := range call.Args {
				if arg != fnLit {
					w.walk(arg, s)
				}
			}
			w.walk(fnLit.Body, inner)
			return false
		}

		w.visit(call, c, s)
		return true
	})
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
				v.routeNamesOpen = fmt.Sprintf("%s names a route with a value known only at run time", w.pos(call))
			}
			return
		}
		v.declaredRoutes = append(v.declaredRoutes, s.namePrefix+name)

	case c.is(httpPath, "Router", "Resource", "APIResource"):
		name, ok := arg(0)
		if !ok || !s.namesKnown {
			if v.routeNamesOpen == "" {
				v.routeNamesOpen = fmt.Sprintf("%s declares a resource named at run time", w.pos(call))
			}
			return
		}
		actions := []string{"index", "store", "show", "update", "update.patch", "destroy"}
		if c.name == "Resource" {
			actions = append(actions, "create", "edit")
		}
		for _, action := range actions {
			v.declaredRoutes = append(v.declaredRoutes, s.namePrefix+name+"."+action)
		}

	// Route names used.
	case c.is(httpPath, "Context", "RedirectToRoute"),
		c.is(httpPath, "Response", "RedirectRoute"),
		c.is(httpPath, "Router", "URLFor", "URL", "NamedRoute"):
		if name, ok := arg(0); ok {
			v.routeUses = append(v.routeUses, use{w.pos(call.Args[0]), name})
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
		c.is(configPath, "Config", configGetters...):
		if key, ok := arg(0); ok {
			v.configUses = append(v.configUses, use{w.pos(call.Args[0]), key})
		}
	case c.is(contractsPath, "Config", "Set"), c.is(configPath, "Config", "Set"):
		if key, ok := arg(0); ok {
			if v.configSets == nil {
				v.configSets = map[string]bool{}
			}
			v.configSets[key] = true
		}
	case c.is(configPath, "", "Section", "MustSection"):
		if key, ok := arg(1); ok {
			v.configUses = append(v.configUses, use{w.pos(call.Args[1]), key})
		}
	case c.is(configPath, "", "Bind"):
		if key, ok := arg(0); ok {
			v.configUses = append(v.configUses, use{w.pos(call.Args[0]), key})
		}

	// A route's own guard.
	case c.is(httpPath, "Router", routeMethods...):
		w.routeGuards(call, call.Args, s)
	case c.is(httpPath, "Route", "Middleware"):
		if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
			if route, ok := sel.X.(*ast.CallExpr); ok {
				if rc, ok := w.callee(route); ok && rc.is(httpPath, "Router", routeMethods...) {
					w.routeGuards(route, append(route.Args[:len(route.Args):len(route.Args)], call.Args...), s)
				}
			}
		}

	// Relations and columns, on a query or a load.
	default:
		w.modelCall(call, c)
	}
}

var configGetters = []string{
	"Get", "GetString", "GetInt", "GetInt64", "GetBool", "GetFloat",
	"GetSlice", "GetMap", "GetStringSlice", "GetStringMap",
}

// check runs the checks that needed the whole module.
func (v *vetter) check() {
	v.checkRoutes()
	v.checkViews()
	v.checkConfig()
	v.checkAuthorize()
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

// routeDeclared matches a used name against the declared ones. A
// declaration inside a function that receives its router may sit under a
// group prefix its caller adds, so a declared name matches any use that
// ends with it.
func (v *vetter) routeDeclared(name string) bool {
	for _, declared := range v.declaredRoutes {
		if name == declared || strings.HasSuffix(name, "."+declared) {
			return true
		}
	}
	return false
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
