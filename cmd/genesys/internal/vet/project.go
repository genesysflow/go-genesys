package vet

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/token"
	"os"
	"path/filepath"
	"strings"

	"github.com/genesysflow/go-genesys/config"
	"github.com/genesysflow/go-genesys/view"
	"gopkg.in/yaml.v3"
)

// loadProject reads what the application's files declare: its views and
// its configuration.
func (v *vetter) loadProject() {
	configDir := filepath.Join(v.root, "config")
	if index, err := loadConfig(configDir); err == nil {
		v.config = index
		for _, file := range index.files {
			v.ignoreDirectives(file)
		}
	}

	// The views directory is where the view provider looks: view.path,
	// relative to the application root, or resources/views.
	viewsDir := filepath.Join(v.root, "resources", "views")
	if _, err := os.Stat(configDir); err == nil {
		cfg := config.New()
		if err := cfg.Load(configDir); err == nil {
			if path := cfg.GetString("view.path"); path != "" {
				if !filepath.IsAbs(path) {
					path = filepath.Join(v.root, path)
				}
				viewsDir = path
			}
		}
	}
	if info, err := os.Stat(viewsDir); err == nil && info.IsDir() {
		names, err := view.Names(viewsDir)
		if err != nil {
			v.skip("views: %v", err)
			return
		}
		v.views = &viewIndex{dir: viewsDir, names: map[string]bool{}}
		for _, name := range names {
			v.views.names[name] = true
		}
		if err := v.loadTemplates(viewsDir); err != nil {
			v.skip("templates: %v", err)
		}
	}
}

type viewIndex struct {
	dir   string
	names map[string]bool
}

func (i *viewIndex) exists(name string) bool { return i.names[name] }

func (i *viewIndex) rel(root string) string {
	if rel, err := filepath.Rel(root, i.dir); err == nil {
		return rel
	}
	return i.dir
}

// configIndex is the configuration files as written - before ${VAR}
// interpolation, so a key whose variable is unset still counts as there.
type configIndex struct {
	files map[string]string // section -> file
	data  map[string]any
}

func loadConfig(dir string) (*configIndex, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	index := &configIndex{files: map[string]string{}, data: map[string]any{}}
	for _, entry := range entries {
		name := entry.Name()
		ext := filepath.Ext(name)
		if entry.IsDir() || (ext != ".yaml" && ext != ".yml" && ext != ".json") {
			continue
		}
		path := filepath.Join(dir, name)
		content, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		var parsed map[string]any
		if ext == ".json" {
			err = json.Unmarshal(content, &parsed)
		} else {
			err = yaml.Unmarshal(content, &parsed)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		section := strings.TrimSuffix(name, ext)
		index.files[section] = path
		index.data[section] = parsed
	}
	return index, nil
}

// has reports whether a dotted key leads to an entry, even an empty one.
func (i *configIndex) has(key string) bool {
	current := any(i.data)
	for _, part := range strings.Split(key, ".") {
		m, ok := current.(map[string]any)
		if !ok {
			return false
		}
		if current, ok = m[part]; !ok {
			return false
		}
	}
	return true
}

// authorizeUse is an auth.Authorize guard on a route whose path is known.
type authorizeUse struct {
	pos   token.Position
	param string
	path  string
}

// routeGuards records the auth.Authorize guards among a route's
// middleware, with the route's full path when every prefix is known.
func (w *walker) routeGuards(route *ast.CallExpr, args []ast.Expr, s scope) {
	if !s.pathKnown || len(route.Args) == 0 {
		return
	}
	path, ok := w.stringValue(route.Args[0])
	if !ok {
		return
	}
	for _, arg := range args[min(2, len(args)):] {
		call, ok := ast.Unparen(arg).(*ast.CallExpr)
		if !ok {
			continue
		}
		c, ok := w.callee(call)
		if !ok || !c.is(authPath, "", "Authorize") {
			w.guardHelper(call, s.pathPrefix+path)
			continue
		}
		if len(call.Args) < 2 {
			continue
		}
		param, ok := w.stringValue(call.Args[1])
		if !ok {
			continue
		}
		w.v.authorizers = append(w.v.authorizers, authorizeUse{pos: w.pos(call.Args[1]), param: param, path: s.pathPrefix + path})
	}
}

func (v *vetter) checkAuthorize() {
	for _, a := range v.authorizers {
		if !hasParam(a.path, a.param) {
			v.report(a.pos, "authorize", "auth.Authorize binds {%s}, but the route %q has no such parameter", a.param, a.path)
		}
	}
}

// hasParam reports whether a route path declares the parameter, in
// either spelling: {post}, {post?}, :post or :post?.
func hasParam(path, name string) bool {
	for _, segment := range strings.Split(path, "/") {
		for _, form := range []string{"{" + name + "}", "{" + name + "?}"} {
			if strings.Contains(segment, form) {
				return true
			}
		}
		for rest := segment; ; {
			i := strings.IndexByte(rest, ':')
			if i < 0 {
				break
			}
			rest = rest[i+1:]
			end := strings.IndexFunc(rest, func(c rune) bool {
				return !(c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z')
			})
			if end < 0 {
				end = len(rest)
			}
			if rest[:end] == name {
				return true
			}
			rest = rest[end:]
		}
	}
	return false
}
