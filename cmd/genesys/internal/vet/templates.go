package vet

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"text/template/parse"

	"gopkg.in/yaml.v3"
)

// viewExtensions are the files the view manager loads as templates.
var viewExtensions = map[string]bool{".html": true, ".gohtml": true, ".tmpl": true}

// loadTemplates reads the names the views spell as strings: the config
// keys, route names and components they use and the templates they
// include. Parsed without the helpers, as view.Names does, so a helper
// the application registers does not fail the parse.
func (v *vetter) loadTemplates(dir string) error {
	return filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !viewExtensions[filepath.Ext(path)] {
			return nil
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		name := strings.ReplaceAll(strings.TrimSuffix(filepath.ToSlash(rel), filepath.Ext(rel)), "/", ".")

		v.ignoreDirectivesIn(path, content)

		tree := parse.New(name)
		tree.Mode = parse.SkipFuncCheck | parse.ParseComments
		defined := map[string]*parse.Tree{}
		if _, err := tree.Parse(string(content), "", "", defined); err != nil {
			return fmt.Errorf("view %s: %w", name, err)
		}
		t := &templateWalk{v: v, file: path, content: content}
		for _, tree := range defined {
			t.walk(tree.Root)
		}
		return nil
	})
}

type templateWalk struct {
	v       *vetter
	file    string
	content []byte
}

func (t *templateWalk) use(node parse.Node, name string) use {
	offset := min(int(node.Position()), len(t.content))
	before := t.content[:offset]
	line := bytes.Count(before, []byte("\n")) + 1
	column := offset - bytes.LastIndexByte(before, '\n')
	return use{pos: position(t.file, line, column), name: name}
}

func (t *templateWalk) walk(node parse.Node) {
	switch n := node.(type) {
	case *parse.ListNode:
		if n == nil {
			return
		}
		for _, child := range n.Nodes {
			t.walk(child)
		}
	case *parse.ActionNode:
		t.walk(n.Pipe)
	case *parse.PipeNode:
		if n == nil {
			return
		}
		for _, cmd := range n.Cmds {
			t.walk(cmd)
		}
	case *parse.CommandNode:
		if len(n.Args) >= 2 {
			if ident, ok := n.Args[0].(*parse.IdentifierNode); ok {
				if arg, ok := n.Args[1].(*parse.StringNode); ok {
					switch ident.Ident {
					case "config":
						t.v.configUses = append(t.v.configUses, t.use(arg, arg.Text))
					case "route":
						t.v.routeUses = append(t.v.routeUses, routeUse{use: t.use(arg, arg.Text)})
					case "component":
						t.v.components = append(t.v.components, t.use(arg, arg.Text))
					}
				}
			}
		}
		for _, arg := range n.Args {
			t.walk(arg)
		}
	case *parse.IfNode:
		t.branch(&n.BranchNode)
	case *parse.RangeNode:
		t.branch(&n.BranchNode)
	case *parse.WithNode:
		t.branch(&n.BranchNode)
	case *parse.TemplateNode:
		t.v.includes = append(t.v.includes, t.use(n, n.Name))
		t.walk(n.Pipe)
	}
}

func (t *templateWalk) branch(n *parse.BranchNode) {
	t.walk(n.Pipe)
	t.walk(n.List)
	t.walk(n.ElseList)
}

// checkComponents checks {{component "name"}} against the views under
// components/, and {{template "name"}} against every view and define.
func (v *vetter) checkComponents() {
	if v.views == nil {
		return
	}
	for _, u := range v.components {
		if !v.views.exists("components." + u.name) {
			v.report(u.pos, "view", "component %q does not exist: there is no components/%s in %s", u.name, u.name, v.views.rel(v.root))
		}
	}
	for _, u := range v.includes {
		if !v.views.exists(u.name) {
			v.report(u.pos, "view", "template %q is not defined in %s", u.name, v.views.rel(v.root))
		}
	}
}

// checkLayout checks the default layout config/view.yaml names.
func (v *vetter) checkLayout() {
	if v.views == nil || v.config == nil {
		return
	}
	section, ok := v.config.data["view"].(map[string]any)
	if !ok {
		return
	}
	layout, ok := section["layout"].(string)
	if !ok || layout == "" || strings.Contains(layout, "${") {
		return
	}
	if v.views.exists(layout) {
		return
	}
	file := v.config.files["view"]
	line, column := yamlKeyPosition(file, "layout")
	v.report(position(file, line, column), "view", "layout %q does not exist in %s", layout, v.views.rel(v.root))
}

// yamlKeyPosition finds where a top-level key's value is written, or the
// file's first line.
func yamlKeyPosition(file string, key string) (int, int) {
	content, err := os.ReadFile(file)
	if err != nil {
		return 1, 1
	}
	var doc yaml.Node
	if yaml.Unmarshal(content, &doc) != nil || len(doc.Content) == 0 {
		return 1, 1
	}
	mapping := doc.Content[0]
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			return mapping.Content[i+1].Line, mapping.Content[i+1].Column
		}
	}
	return 1, 1
}

// ignoreDirectives honours genesys:vet-ignore on a line of a file that
// is not Go - a template, a YAML file - however it is commented there.
func (v *vetter) ignoreDirectives(path string) {
	if content, err := os.ReadFile(path); err == nil {
		v.ignoreDirectivesIn(path, content)
	}
}

func (v *vetter) ignoreDirectivesIn(path string, content []byte) {
	for i, line := range bytes.Split(content, []byte("\n")) {
		if bytes.Contains(line, []byte("genesys:vet-ignore")) {
			v.ignoreLine(path, i+1)
		}
	}
}
