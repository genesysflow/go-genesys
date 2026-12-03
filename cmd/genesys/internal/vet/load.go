package vet

import (
	"bufio"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"slices"
	"strings"

	"golang.org/x/tools/go/gcexportdata"
	"golang.org/x/tools/go/packages"
)

// load lists the packages, then type-checks the main module's own one at
// a time, their dependencies read from the compiler's export data.
//
// packages.Load can type-check them itself, but it checks packages
// concurrently, and go/types in Go 1.27 races when two checkers share an
// imported package. One checker at a time is what a vet run needs anyway.
func load(dir string, env []string, patterns []string) ([]*packages.Package, error) {
	cfg := &packages.Config{
		Mode: packages.NeedName | packages.NeedFiles | packages.NeedCompiledGoFiles |
			packages.NeedImports | packages.NeedDeps | packages.NeedExportFile |
			packages.NeedTypesSizes | packages.NeedModule,
		Dir: dir,
		Env: env,
	}
	pkgs, err := packages.Load(cfg, patterns...)
	if err != nil {
		return nil, err
	}
	if len(pkgs) == 0 {
		// Asked for export data, go/packages drops a failed `go list` -
		// one that cannot resolve the module graph, say - and reports no
		// packages. Listing again without it returns the go command's
		// error; if that also finds nothing, nothing matched.
		listed, err := packages.Load(&packages.Config{Mode: packages.NeedName, Dir: dir, Env: env}, patterns...)
		if err != nil {
			return nil, loadError([]string{err.Error()})
		}
		if len(listed) > 0 {
			return nil, loadError([]string{"go list found packages but listed none with export data"})
		}
		return nil, nil
	}

	var problems []string
	note := func(msg string) {
		if !slices.Contains(problems, msg) {
			problems = append(problems, msg)
		}
	}
	packages.Visit(pkgs, nil, func(pkg *packages.Package) {
		for _, e := range pkg.Errors {
			note(e.Msg)
		}
	})
	if len(problems) > 0 {
		return nil, loadError(problems)
	}

	fset := token.NewFileSet()
	imported := map[string]*types.Package{}
	for _, pkg := range pkgs {
		if pkg.Module == nil || !pkg.Module.Main {
			continue
		}

		pkg.Fset = fset
		for _, name := range pkg.CompiledGoFiles {
			file, err := parser.ParseFile(fset, name, nil, parser.ParseComments|parser.SkipObjectResolution)
			if err != nil {
				note(err.Error())
				continue
			}
			pkg.Syntax = append(pkg.Syntax, file)
		}

		pkg.TypesInfo = &types.Info{
			Types:      map[ast.Expr]types.TypeAndValue{},
			Defs:       map[*ast.Ident]types.Object{},
			Uses:       map[*ast.Ident]types.Object{},
			Selections: map[*ast.SelectorExpr]*types.Selection{},
			Instances:  map[*ast.Ident]types.Instance{},
			Implicits:  map[ast.Node]types.Object{},
		}
		conf := types.Config{
			Importer: exportImporter{pkg: pkg, fset: fset, imported: imported},
			Sizes:    pkg.TypesSizes,
			Error:    func(err error) { note(err.Error()) },
		}
		pkg.Types, _ = conf.Check(pkg.PkgPath, fset, pkg.Syntax, pkg.TypesInfo)
	}
	if len(problems) > 0 {
		return nil, loadError(problems)
	}
	return pkgs, nil
}

func loadError(problems []string) error {
	return fmt.Errorf("%w:\n  %s", ErrLoad, strings.Join(problems, "\n  "))
}

// exportImporter resolves a package's imports from export data, sharing
// what it has read across packages so a type is the same type in each.
type exportImporter struct {
	pkg      *packages.Package
	fset     *token.FileSet
	imported map[string]*types.Package
}

func (i exportImporter) Import(path string) (*types.Package, error) {
	if path == "unsafe" {
		return types.Unsafe, nil
	}
	dep, ok := i.pkg.Imports[path]
	if !ok {
		return nil, fmt.Errorf("%s imports %q, which was not loaded", i.pkg.PkgPath, path)
	}
	if done, ok := i.imported[dep.PkgPath]; ok && done.Complete() {
		return done, nil
	}
	if dep.ExportFile == "" {
		return nil, fmt.Errorf("no export data for %s", dep.PkgPath)
	}

	file, err := os.Open(dep.ExportFile)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	// Before Go 1.28, `go list -export` writes an archive that only
	// NewReader unwraps; the module supports Go 1.26.
	//lint:ignore SA1019 needed to read Go 1.26 and 1.27 export files
	reader, err := gcexportdata.NewReader(bufio.NewReader(file))
	if err != nil {
		return nil, fmt.Errorf("reading export data for %s: %w", dep.PkgPath, err)
	}
	return gcexportdata.Read(reader, i.fset, i.imported, dep.PkgPath)
}
