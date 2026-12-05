package vet

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"strings"

	"golang.org/x/tools/go/packages"
)

// index reads what a check made from one package needs from every other
// before the walk: function bodies, the functions held in variables,
// how often each function is referred to, the event names the module's
// types declare and the tables its models map to.
//
// A package is type-checked on its own, its imports read from export
// data, so the same function is a different object in each package that
// sees it. Everything shared is keyed by name - funcKey - not by object.
func (v *vetter) index(pkg *packages.Package) {
	v.ownPkgs[pkg.PkgPath] = pkg
	v.fset = pkg.Fset
	if pkg.Types != nil {
		scope := pkg.Types.Scope()
		for _, name := range scope.Names() {
			if tn, ok := scope.Lookup(name).(*types.TypeName); ok && !tn.IsAlias() {
				v.ownTypes[pkg.PkgPath+"."+name] = tn
				// A struct emitted with events.Emit is named after its type.
				v.eventNames[pkg.PkgPath+"."+name] = true
			}
		}
	}

	assigned := map[types.Object]int{}
	for _, file := range pkg.Syntax {
		for _, decl := range file.Decls {
			if gd, ok := decl.(*ast.GenDecl); ok && gd.Tok == token.VAR {
				v.indexDescriptors(pkg, gd)
				continue
			}
			fd, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			fn, ok := pkg.TypesInfo.Defs[fd.Name].(*types.Func)
			if !ok {
				continue
			}
			v.funcs[fn.FullName()] = &funcSource{pkg: pkg, params: paramObjects(pkg, fd.Type), body: fd.Body}
			v.indexMethod(pkg, fd, fn)
		}

		ast.Inspect(file, func(n ast.Node) bool {
			var lhs []ast.Expr
			var rhs []ast.Expr
			switch s := n.(type) {
			case *ast.AssignStmt:
				lhs, rhs = s.Lhs, s.Rhs
			case *ast.ValueSpec:
				for _, name := range s.Names {
					lhs = append(lhs, name)
				}
				rhs = s.Values
			default:
				return true
			}
			for i, l := range lhs {
				ident, ok := l.(*ast.Ident)
				if !ok {
					continue
				}
				obj := pkg.TypesInfo.ObjectOf(ident)
				if obj == nil {
					continue
				}
				assigned[obj]++
				if len(lhs) != len(rhs) {
					continue
				}
				if lit, ok := ast.Unparen(rhs[i]).(*ast.FuncLit); ok {
					key := litKey(lit)
					v.localFuncs[obj] = key
					v.funcs[key] = &funcSource{pkg: pkg, params: paramObjects(pkg, lit.Type), body: lit.Body}
				}
			}
			return true
		})
	}
	// A variable assigned more than once may hold either function.
	for obj, n := range assigned {
		if n > 1 {
			delete(v.localFuncs, obj)
		}
	}

	for _, obj := range pkg.TypesInfo.Uses {
		switch o := obj.(type) {
		case *types.Func:
			v.refs[o.FullName()]++
		case *types.Var:
			if key, ok := v.localFuncs[o]; ok {
				v.refs[key]++
			}
		}
	}
}

func paramObjects(pkg *packages.Package, ft *ast.FuncType) []types.Object {
	var params []types.Object
	if ft.Params == nil {
		return nil
	}
	for _, field := range ft.Params.List {
		if len(field.Names) == 0 {
			params = append(params, nil)
			continue
		}
		for _, name := range field.Names {
			params = append(params, pkg.TypesInfo.Defs[name])
		}
	}
	return params
}

// indexMethod reads the methods whose return value names something: an
// event's Name() and a model's TableName().
func (v *vetter) indexMethod(pkg *packages.Package, fd *ast.FuncDecl, fn *types.Func) {
	sig, ok := fn.Type().(*types.Signature)
	if !ok || sig.Recv() == nil || sig.Params().Len() != 0 || sig.Results().Len() != 1 {
		return
	}
	if basic, ok := sig.Results().At(0).Type().(*types.Basic); !ok || basic.Kind() != types.String {
		return
	}
	value, isConst := returnedConstant(pkg, fd.Body)

	switch fn.Name() {
	case "Name":
		if isConst {
			v.eventNames[value] = true
		} else if v.eventsOpen == "" {
			v.eventsOpen = fmt.Sprintf("%s returns a name known only at run time", v.where(pkg.Fset.Position(fd.Pos())))
		}
	case "TableName":
		named := namedOf(sig.Recv().Type())
		if named == nil {
			return
		}
		key := typeKey(named)
		if isConst {
			v.tableNames()[key] = value
		} else {
			v.tableNames()[key] = ""
		}
	}
}

// returnedConstant is the constant a body of one return statement
// returns.
func returnedConstant(pkg *packages.Package, body *ast.BlockStmt) (string, bool) {
	if body == nil || len(body.List) != 1 {
		return "", false
	}
	ret, ok := body.List[0].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		return "", false
	}
	tv, ok := pkg.TypesInfo.Types[ret.Results[0]]
	if !ok || tv.Value == nil || tv.Value.Kind() != constant.String {
		return "", false
	}
	return constant.StringVal(tv.Value), true
}

// typeKey names a named type across packages.
func typeKey(named *types.Named) string {
	obj := named.Obj()
	if obj.Pkg() == nil {
		return obj.Name()
	}
	return obj.Pkg().Path() + "." + obj.Name()
}

// indexDependencies notes a dependency outside the framework that
// imports its events package: it may dispatch events under names this
// check cannot read.
func (v *vetter) indexDependencies(pkgs []*packages.Package) {
	packages.Visit(pkgs, nil, func(pkg *packages.Package) {
		if v.eventsOpen != "" || pkg.Module == nil || pkg.Module.Main || strings.HasPrefix(pkg.PkgPath, frameworkPath+"/") {
			return
		}
		if _, ok := pkg.Imports[eventsPath]; ok {
			v.eventsOpen = fmt.Sprintf("%s imports the events package and may dispatch events by names out of sight", pkg.PkgPath)
		}
	})
}

// indexDescriptors reads the names a generated table descriptor holds -
// var Posts = struct{ database.Table[Post]; Slug string }{Slug: "slug"} -
// so a name passed as models.Posts.Slug is checked like the literal.
func (v *vetter) indexDescriptors(pkg *packages.Package, gd *ast.GenDecl) {
	for _, spec := range gd.Specs {
		vs, ok := spec.(*ast.ValueSpec)
		if !ok || len(vs.Names) != 1 || len(vs.Values) != 1 {
			continue
		}
		lit, ok := ast.Unparen(vs.Values[0]).(*ast.CompositeLit)
		if !ok {
			continue
		}
		obj := pkg.TypesInfo.Defs[vs.Names[0]]
		if obj == nil || !isDescriptor(obj.Type()) {
			continue
		}
		for _, elt := range lit.Elts {
			kv, ok := elt.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			key, ok := kv.Key.(*ast.Ident)
			if !ok {
				continue
			}
			value, ok := returnedValue(pkg, kv.Value)
			if ok {
				v.descriptors[pkg.PkgPath+"."+obj.Name()+"."+key.Name] = value
			}
		}
	}
}

// isDescriptor reports whether a type is a struct that embeds
// database.Table.
func isDescriptor(t types.Type) bool {
	st, ok := t.Underlying().(*types.Struct)
	if !ok {
		return false
	}
	for i := range st.NumFields() {
		field := st.Field(i)
		named := namedOf(field.Type())
		if field.Embedded() && named != nil && named.Obj().Pkg() != nil &&
			named.Obj().Pkg().Path() == databasePath && named.Obj().Name() == "Table" {
			return true
		}
	}
	return false
}

// returnedValue is an expression's constant string value.
func returnedValue(pkg *packages.Package, expr ast.Expr) (string, bool) {
	tv, ok := pkg.TypesInfo.Types[expr]
	if !ok || tv.Value == nil || tv.Value.Kind() != constant.String {
		return "", false
	}
	return constant.StringVal(tv.Value), true
}
