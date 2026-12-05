package vet

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"slices"
	"strings"

	"golang.org/x/tools/go/packages"
)

// routeDecl is a route name declared with .Name or a resource.
type routeDecl struct {
	name      string
	path      string // the full path, when pathKnown
	pathKnown bool
	pos       token.Position
	group     string // the top-level function it is declared in
}

// routeUse is a route name a call generates a URL for, with the
// parameter names it passes when they are spelled out.
type routeUse struct {
	use
	params      []string
	paramsKnown bool
}

// handlerRoute is one route a handler serves.
type handlerRoute struct {
	path      string
	pathKnown bool
}

// bindUse is a model bound from a route parameter inside a function: the
// keys of the functions around it, innermost first.
type bindUse struct {
	pos   token.Position
	param string
	fn    string
	verb  string // "binds" or "reads"
	chain []string

	// form is the form request type whose method the use is in, if it is
	// in one: its routes are those whose handlers validate the request.
	form string
}

// guardHelperUse is a route guard built by a function of the
// application's own - can((*PostPolicy).Update) - whose body may be an
// auth.Authorize.
type guardHelperUse struct {
	helper string // funcKey
	args   []argValue
	pos    token.Position
	path   string
}

// argValue is a call argument: its constant string value, if it has one.
type argValue struct {
	value string
	known bool
	pos   token.Position
}

// litKey names a function literal across packages: the file set is
// shared, so its position is unique.
func litKey(lit *ast.FuncLit) string {
	return fmt.Sprintf("lit@%d", lit.Pos())
}

// namedRoutePath is the path of the route a .Name call names: the route
// method call it is chained on, through any .Middleware.
func (w *walker) namedRoutePath(call *ast.CallExpr, s scope) (string, bool) {
	expr := call.Fun
	for {
		sel, ok := expr.(*ast.SelectorExpr)
		if !ok {
			return "", false
		}
		route, ok := ast.Unparen(sel.X).(*ast.CallExpr)
		if !ok {
			return "", false
		}
		c, ok := w.callee(route)
		if !ok {
			return "", false
		}
		switch {
		case c.is(httpPath, "Route", "Middleware"):
			expr = route.Fun
			continue
		case c.is(httpPath, "Router", routeMethods...):
			if !s.pathKnown || len(route.Args) == 0 {
				return "", false
			}
			path, ok := w.stringValue(route.Args[0])
			if !ok {
				return "", false
			}
			return s.pathPrefix + path, true
		}
		return "", false
	}
}

// routeParams reads the parameter names a URL call passes: none, or the
// constant keys of a map literal, the argument at index at - after the
// name, and a TemporarySignedURL's lifetime. Anything else is unknown.
func (w *walker) routeParams(call *ast.CallExpr, at int) ([]string, bool) {
	switch {
	case len(call.Args) == at:
		return nil, true
	case len(call.Args) != at+1 || call.Ellipsis.IsValid():
		return nil, false
	}
	lit, ok := ast.Unparen(call.Args[at]).(*ast.CompositeLit)
	if !ok {
		return nil, false
	}
	var keys []string
	for _, elt := range lit.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			return nil, false
		}
		key, ok := w.stringValue(kv.Key)
		if !ok {
			return nil, false
		}
		keys = append(keys, key)
	}
	return keys, true
}

// routeHandler records the handler a route runs, keyed so a model bound
// inside it can be checked against the route's path.
func (w *walker) routeHandler(call *ast.CallExpr, s scope) {
	if len(call.Args) < 2 {
		return
	}
	route := handlerRoute{pathKnown: s.pathKnown}
	if path, ok := w.stringValue(call.Args[0]); ok {
		route.path = s.pathPrefix + path
	} else {
		route.pathKnown = false
	}

	key, counted := w.handlerKey(call.Args[1])
	if key == "" {
		return
	}
	w.v.handlers[key] = append(w.v.handlers[key], route)
	if counted {
		w.v.handlerRefs[key]++
	}
}

// handlerKey is the key of the function a handler expression runs: a
// literal, a function or method value, a variable holding a literal, or
// the function a factory call - home(settings) - is. counted reports
// whether the expression is one of the function's references.
func (w *walker) handlerKey(expr ast.Expr) (key string, counted bool) {
	switch e := ast.Unparen(expr).(type) {
	case *ast.FuncLit:
		return litKey(e), false
	case *ast.CallExpr:
		return w.funcRef(e.Fun)
	}
	return w.funcRef(expr)
}

// funcRef is the key of the function an identifier or selector refers
// to, and whether it is counted among that function's references.
func (w *walker) funcRef(expr ast.Expr) (string, bool) {
	var ident *ast.Ident
	switch e := ast.Unparen(expr).(type) {
	case *ast.Ident:
		ident = e
	case *ast.SelectorExpr:
		ident = e.Sel
	default:
		return "", false
	}
	switch obj := w.pkg.TypesInfo.Uses[ident].(type) {
	case *types.Func:
		return obj.FullName(), true
	case *types.Var:
		if key, ok := w.v.localFuncs[obj]; ok {
			return key, true
		}
	}
	return "", false
}

// routeDeclared matches a used name against the declared ones. A
// declaration inside a function that receives its router may sit under a
// group prefix its caller adds, so a declared name matches any use that
// ends with it.
func (v *vetter) routeDeclared(name string) bool {
	return len(v.routeMatches(name)) > 0
}

func (v *vetter) routeMatches(name string) []routeDecl {
	var exact, suffix []routeDecl
	for _, declared := range v.declaredRoutes {
		switch {
		case name == declared.name:
			exact = append(exact, declared)
		case strings.HasSuffix(name, "."+declared.name):
			suffix = append(suffix, declared)
		}
	}
	if len(exact) > 0 {
		return exact
	}
	return suffix
}

// checkDuplicateRoutes reports a name declared twice in one function -
// the second silently replaces the first in the router's index, so every
// URL generated for the first points at the second. Declarations in two
// functions may sit under different group prefixes, and are left alone.
func (v *vetter) checkDuplicateRoutes() {
	first := map[[2]string]routeDecl{}
	for _, decl := range v.declaredRoutes {
		key := [2]string{decl.group, decl.name}
		earlier, seen := first[key]
		if !seen {
			first[key] = decl
			continue
		}
		if earlier.pathKnown && decl.pathKnown && earlier.path == decl.path {
			continue // the same path under two methods: the URL is the same
		}
		v.report(decl.pos, "route", "route name %q is already declared at %s", decl.name, v.where(earlier.pos))
	}
}

// checkRouteParams checks the parameters a URL call passes against the
// path of the route it names, when the name resolves to one path.
func (v *vetter) checkRouteParams() {
	if v.routeNamesOpen != "" {
		return
	}
	for _, u := range v.routeUses {
		if !u.paramsKnown {
			continue
		}
		matches := v.routeMatches(u.name)
		if len(matches) == 0 {
			continue
		}
		path := matches[0].path
		if slices.ContainsFunc(matches, func(m routeDecl) bool { return !m.pathKnown || m.path != path }) {
			continue // the name resolves to more than one path, or to one out of sight
		}

		params := pathParams(path)
		var missing []string
		for _, p := range params {
			if !p.optional && !slices.Contains(u.params, p.name) {
				missing = append(missing, p.name)
			}
		}
		if len(missing) == 0 {
			continue
		}
		// A key the path does not declare is only reported beside a
		// missing one: a caller's group prefix may declare it.
		var extra []string
		for _, given := range u.params {
			if !slices.ContainsFunc(params, func(p pathParam) bool { return p.name == given }) {
				extra = append(extra, given)
			}
		}
		msg := fmt.Sprintf("route %q needs {%s}", u.name, strings.Join(missing, "}, {"))
		if len(extra) > 0 {
			msg += fmt.Sprintf(", but is given %s", strings.Join(quoteAll(extra), ", "))
		}
		v.report(u.pos, "param", "%s; its path is %q", msg, path)
	}
}

func quoteAll(values []string) []string {
	out := make([]string, len(values))
	for i, value := range values {
		out[i] = fmt.Sprintf("%q", value)
	}
	return out
}

// pathParam is one parameter a route path declares.
type pathParam struct {
	name     string
	optional bool
}

// pathParams lists the parameters of a route path, in either spelling -
// {post}, {post?}, :post, :post? - and with a constraint (:id<int>).
func pathParams(path string) []pathParam {
	var params []pathParam
	for i := 0; i < len(path); i++ {
		switch path[i] {
		case '\\':
			i++ // an escaped character is literal
		case '{':
			end := strings.IndexByte(path[i:], '}')
			if end < 0 {
				return params
			}
			name := path[i+1 : i+end]
			p := pathParam{name: strings.TrimSuffix(name, "?"), optional: strings.HasSuffix(name, "?")}
			params = append(params, p)
			i += end
		case ':':
			end := i + 1
			for end < len(path) && isParamChar(path[end]) {
				end++
			}
			p := pathParam{name: path[i+1 : end]}
			if end < len(path) && path[end] == '<' {
				if close := strings.IndexByte(path[end:], '>'); close >= 0 {
					end += close + 1
				}
			}
			if end < len(path) && path[end] == '?' {
				p.optional = true
				end++
			}
			if p.name != "" {
				params = append(params, p)
			}
			i = end - 1
		}
	}
	return params
}

func isParamChar(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// checkBinds checks a BindModel's parameter against the routes the
// function it is in serves. The innermost enclosing function that is a
// handler decides; one that is also called or passed anywhere else may
// run under a route this check cannot see, and is left alone.
func (v *vetter) checkBinds() {
	for _, b := range v.binds {
		routes, known := v.routesOf(b.chain)
		whose := "it handles"
		if !known && b.form != "" && len(b.chain) > 0 && v.refs[b.chain[len(b.chain)-1]] == 0 {
			// A form request's method - PrepareForValidation reading the
			// route's parameter - runs under the routes whose handlers
			// validate the request, and is called from nowhere else.
			routes, known = v.formRoutes(b.form)
			whose = "whose handler validates " + v.formNames[b.form]
		}
		if !known {
			continue
		}
		// A handler shared by /users/{user} and /me may bind only where
		// the parameter is there: only a parameter no route declares is
		// a mistake.
		if slices.ContainsFunc(routes, func(r handlerRoute) bool { return hasParam(r.path, b.param) }) {
			continue
		}
		var paths []string
		for _, r := range routes {
			if !slices.Contains(paths, r.path) {
				paths = append(paths, r.path)
			}
		}
		verb := b.verb
		if verb == "" {
			verb = "binds"
		}
		if len(paths) == 1 {
			v.report(b.pos, "param", "%s %s {%s}, but the route %q %s has no such parameter", b.fn, verb, b.param, paths[0], whose)
		} else {
			v.report(b.pos, "param", "%s %s {%s}, but none of the routes %s has such a parameter: %s", b.fn, verb, b.param, whose, strings.Join(quoteAll(paths), ", "))
		}
	}
}

// routesOf returns the routes served by the innermost function of chain
// that serves any, or false when vet cannot tell: the function is also
// called, not only routed, or a path is built at run time.
func (v *vetter) routesOf(chain []string) ([]handlerRoute, bool) {
	for _, key := range chain {
		routes := v.handlers[key]
		if len(routes) == 0 {
			if v.refs[key] > 0 {
				return nil, false // called, not routed: the route is out of sight
			}
			continue
		}
		if v.refs[key] != v.handlerRefs[key] {
			return nil, false
		}
		if slices.ContainsFunc(routes, func(r handlerRoute) bool { return !r.pathKnown }) {
			return nil, false
		}
		return routes, true
	}
	return nil, false
}

// formRoutes returns the routes whose handlers validate the form request
// type form, or false when vet cannot tell for every one of them.
func (v *vetter) formRoutes(form string) ([]handlerRoute, bool) {
	sites := v.formSites[form]
	if v.formsOpen || len(sites) == 0 {
		return nil, false
	}
	var all []handlerRoute
	for _, chain := range sites {
		routes, known := v.routesOf(chain)
		if !known {
			return nil, false
		}
		all = append(all, routes...)
	}
	return all, true
}

// enclosingForm is the receiver type of the method the current node is
// in - its key, and its name as messages print it - or "" outside one.
func (w *walker) enclosingForm() (string, string) {
	for i := len(w.stack) - 1; i >= 0; i-- {
		fn, ok := w.stack[i].(*ast.FuncDecl)
		if !ok {
			continue
		}
		obj, ok := w.pkg.TypesInfo.Defs[fn.Name].(*types.Func)
		if !ok {
			return "", ""
		}
		recv := obj.Type().(*types.Signature).Recv()
		if recv == nil {
			return "", ""
		}
		t := deref(recv.Type())
		return types.TypeString(t, nil), types.TypeString(t, relativeToPackage)
	}
	return "", ""
}

// guardHelper records a route guard that is a call to one of the
// application's own functions, to look inside once every package is read.
func (w *walker) guardHelper(call *ast.CallExpr, path string) {
	key, _ := w.funcRef(call.Fun)
	if key == "" {
		return
	}
	use := guardHelperUse{helper: key, pos: w.pos(call), path: path}
	for _, arg := range call.Args {
		value, known := w.stringValue(arg)
		use.args = append(use.args, argValue{value: value, known: known, pos: w.pos(arg)})
	}
	w.v.guardHelpers = append(w.v.guardHelpers, use)
}

// checkGuardHelpers follows a guard helper whose body is one
// `return auth.Authorize(...)`, reading the parameter it binds from its
// body or from the helper's own argument.
func (v *vetter) checkGuardHelpers() {
	// A parameter spelled in the helper's body is wrong for every route
	// the helper guards: one finding, naming them.
	type failure struct {
		pos    token.Position
		param  string
		guards []guardHelperUse
	}
	var failures []*failure
	byPos := map[string]*failure{}

	for _, g := range v.guardHelpers {
		src := v.funcs[g.helper]
		if src == nil || src.body == nil || len(src.body.List) != 1 {
			continue
		}
		ret, ok := src.body.List[0].(*ast.ReturnStmt)
		if !ok || len(ret.Results) != 1 {
			continue
		}
		call, ok := ast.Unparen(ret.Results[0]).(*ast.CallExpr)
		if !ok || len(call.Args) < 2 {
			continue
		}
		w := &walker{v: v, pkg: src.pkg}
		c, ok := w.callee(call)
		if !ok || !c.is(authPath, "", "Authorize") {
			continue
		}

		param, pos, ok := src.argument(call.Args[1], g.args)
		if !ok {
			continue
		}
		if hasParam(g.path, param) {
			continue
		}
		key := pos.String() + "\x00" + param
		f := byPos[key]
		if f == nil {
			f = &failure{pos: pos, param: param}
			byPos[key] = f
			failures = append(failures, f)
		}
		f.guards = append(f.guards, g)
	}

	for _, f := range failures {
		if len(f.guards) == 1 {
			g := f.guards[0]
			v.report(f.pos, "authorize", "auth.Authorize binds {%s}, but the route %q (guarded at %s) has no such parameter", f.param, g.path, v.where(g.pos))
			continue
		}
		var paths []string
		for _, g := range f.guards {
			if !slices.Contains(paths, g.path) {
				paths = append(paths, g.path)
			}
		}
		v.report(f.pos, "authorize", "auth.Authorize binds {%s}, but none of the %d routes guarded with it has such a parameter: %s",
			f.param, len(f.guards), strings.Join(quoteAll(paths), ", "))
	}
}

// funcSource is a function's source, for the checks that look inside a
// function from the place it is used.
type funcSource struct {
	pkg    *packages.Package
	params []types.Object
	body   *ast.BlockStmt
}

// argument resolves an expression in the function's body to a constant:
// one written there, or a parameter given a constant by the caller.
func (src *funcSource) argument(expr ast.Expr, args []argValue) (string, token.Position, bool) {
	w := &walker{pkg: src.pkg}
	if value, ok := w.stringValue(expr); ok {
		return value, w.pos(expr), true
	}
	ident, ok := ast.Unparen(expr).(*ast.Ident)
	if !ok {
		return "", token.Position{}, false
	}
	obj := src.pkg.TypesInfo.Uses[ident]
	for i, param := range src.params {
		if param == obj && i < len(args) && args[i].known {
			return args[i].value, args[i].pos, true
		}
	}
	return "", token.Position{}, false
}
