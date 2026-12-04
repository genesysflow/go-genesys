package view

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/template/parse"
)

// RouteReference is a literal route name a template passes to the
// `route` helper.
type RouteReference struct {
	View  string // the view that names it, in dot notation
	Route string
}

// RouteReferences lists every literal route name the views pass to
// `route`, so they can be checked against the router once it is built.
// A name computed at render time is not listed: there is nothing to check
// until it is rendered. A missing views directory has none.
func (m *Manager) RouteReferences() ([]RouteReference, error) {
	if _, err := os.Stat(m.path); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}

	// Parsed without the helpers, so a helper registered after the
	// routes - in a Booted callback - does not fail the check.
	trees, err := parseStatic(m.path)
	if err != nil {
		return nil, err
	}

	var refs []RouteReference
	for _, t := range trees {
		if t.Root == nil {
			continue
		}
		walkRouteCalls(t.Root, func(route string) {
			refs = append(refs, RouteReference{View: t.ParseName, Route: route})
		})
	}

	sort.Slice(refs, func(i, j int) bool {
		if refs[i].View != refs[j].View {
			return refs[i].View < refs[j].View
		}
		return refs[i].Route < refs[j].Route
	})
	return refs, nil
}

// CheckRoutes reports every literal route name the views use that known
// does not recognise, all at once, so a renamed route is caught when the
// application starts rather than by the first reader of the page that
// links to it.
func (m *Manager) CheckRoutes(known func(name string) bool) error {
	refs, err := m.RouteReferences()
	if err != nil {
		return err
	}

	var problems []string
	for _, ref := range refs {
		if !known(ref.Route) {
			problems = append(problems, fmt.Sprintf("%s: route %q is not defined", ref.View, ref.Route))
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("view: templates link to routes that do not exist:\n  %s", strings.Join(problems, "\n  "))
	}
	return nil
}

// walkRouteCalls calls found with the first argument of every
// {{route "literal" ...}} in the tree.
func walkRouteCalls(node parse.Node, found func(string)) {
	switch n := node.(type) {
	case nil:
	case *parse.ListNode:
		if n == nil {
			return
		}
		for _, child := range n.Nodes {
			walkRouteCalls(child, found)
		}
	case *parse.ActionNode:
		walkRouteCalls(n.Pipe, found)
	case *parse.PipeNode:
		if n == nil {
			return
		}
		for _, cmd := range n.Cmds {
			walkRouteCalls(cmd, found)
		}
	case *parse.CommandNode:
		if len(n.Args) >= 2 {
			if ident, ok := n.Args[0].(*parse.IdentifierNode); ok && ident.Ident == "route" {
				if name, ok := n.Args[1].(*parse.StringNode); ok {
					found(name.Text)
				}
			}
		}
		for _, arg := range n.Args {
			walkRouteCalls(arg, found)
		}
	case *parse.IfNode:
		walkBranch(&n.BranchNode, found)
	case *parse.RangeNode:
		walkBranch(&n.BranchNode, found)
	case *parse.WithNode:
		walkBranch(&n.BranchNode, found)
	case *parse.TemplateNode:
		walkRouteCalls(n.Pipe, found)
	}
}

func walkBranch(n *parse.BranchNode, found func(string)) {
	walkRouteCalls(n.Pipe, found)
	walkRouteCalls(n.List, found)
	walkRouteCalls(n.ElseList, found)
}

// Names lists the views under dir without loading them: each file's view
// name, and each template a file defines with {{define}}. Unlike Load it
// needs none of the helpers the application registers, so a tool can ask
// which views exist without starting the application.
func Names(dir string) ([]string, error) {
	trees, err := parseStatic(dir)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(trees))
	for _, t := range trees {
		names = append(names, t.Name)
	}
	sort.Strings(names)
	return names, nil
}

// parseStatic parses every view under dir with unknown functions allowed,
// returning each file's tree and each tree it defines. A tree's ParseName
// is the view whose file holds it.
func parseStatic(dir string) ([]*parse.Tree, error) {
	var trees []*parse.Tree
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !viewExtensions[filepath.Ext(path)] {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}

		name := viewName(rel)
		tree := parse.New(name)
		tree.Mode = parse.SkipFuncCheck | parse.ParseComments
		defined := map[string]*parse.Tree{}
		if _, err := tree.Parse(string(content), "", "", defined); err != nil {
			return fmt.Errorf("view %s: %w", name, err)
		}
		if _, ok := defined[name]; !ok {
			// A file that is only {{define}}s still names a view.
			trees = append(trees, &parse.Tree{Name: name, ParseName: name})
		}
		for _, t := range defined {
			trees = append(trees, t)
		}
		return nil
	})
	return trees, err
}
