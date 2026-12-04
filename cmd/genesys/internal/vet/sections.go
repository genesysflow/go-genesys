package vet

import (
	"go/token"
	"go/types"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"unicode"
)

// sectionUse is a config.Bind or config.Section: the key and the struct
// it is read into.
type sectionUse struct {
	use
	typ types.Type
}

func position(file string, line, column int) token.Position {
	return token.Position{Filename: file, Line: line, Column: column}
}

// checkSections checks a typed section's own name, and the keys its
// struct's fields read against the keys the file sets.
func (v *vetter) checkSections() {
	if v.config == nil {
		return
	}
	for _, u := range v.sections {
		section, _, _ := strings.Cut(u.name, ".")
		if _, ok := v.config.files[section]; !ok {
			v.missingSection(u, section)
			continue
		}
		st := v.sectionStruct(u.typ)
		if st == nil {
			continue
		}
		data, ok := v.config.lookup(u.name)
		if !ok {
			continue // reported by the config check
		}
		m, ok := data.(map[string]any)
		if !ok {
			continue
		}
		rel, _ := filepath.Rel(v.root, v.config.files[section])
		v.sectionFields(st, u.name, m, rel)
	}
}

// missingSection reports a section with no file that nothing sets, when
// its name is a near miss of a file's - "ap" for app.yaml - and its
// struct has a field only the configuration can fill.
func (v *vetter) missingSection(u sectionUse, section string) {
	if v.configOpen {
		return
	}
	for key := range v.configSets {
		if key == section || strings.HasPrefix(key, section+".") {
			return
		}
	}
	st := v.sectionStruct(u.typ)
	if st == nil || !onlyConfigFills(st, map[*types.Struct]bool{}) {
		return
	}
	near := nearest(section, sortedKeys(v.config.files))
	if near == "" {
		return
	}
	v.report(u.pos, "config", "config section %q has no file in config/ and nothing sets it: did you mean %q?", section, near)
}

// sectionStruct is the struct a section is read into, through a named
// type declared in the module.
func (v *vetter) sectionStruct(t types.Type) *types.Struct {
	if t == nil {
		return nil
	}
	// The module's own declaration, read from source, places its fields.
	if named := namedOf(t); named != nil {
		if own, ok := v.ownTypes[typeKey(named)]; ok {
			t = own.Type()
		}
	}
	st, _ := t.Underlying().(*types.Struct)
	return st
}

// onlyConfigFills reports whether some field of the struct has no env or
// default tag to fall back on.
func onlyConfigFills(st *types.Struct, seen map[*types.Struct]bool) bool {
	if seen[st] {
		return false
	}
	seen[st] = true
	for i := range st.NumFields() {
		field := st.Field(i)
		tag := reflect.StructTag(st.Tag(i))
		if !field.Exported() || tag.Get("config") == "-" {
			continue
		}
		if inner, ok := field.Type().Underlying().(*types.Struct); ok && !isDuration(field.Type()) {
			if onlyConfigFills(inner, seen) {
				return true
			}
			continue
		}
		_, hasEnv := tag.Lookup("env")
		_, hasDefault := tag.Lookup("default")
		if !hasEnv && !hasDefault {
			return true
		}
	}
	return false
}

func isDuration(t types.Type) bool {
	named := namedOf(t)
	return named != nil && named.Obj().Pkg() != nil && named.Obj().Pkg().Path() == "time" && named.Obj().Name() == "Duration"
}

// sectionFields reports a field whose key the file does not set when
// the file sets a near miss of it that no field reads: `config:"per_pge"`
// beside `per_page:` in the YAML. A key the file leaves out is otherwise
// fine - the field may have a default, or an env tag.
func (v *vetter) sectionFields(st *types.Struct, prefix string, data map[string]any, file string) {
	type fieldKey struct {
		field *types.Var
		key   string
	}
	var fields []fieldKey
	read := map[string]bool{}
	for i := range st.NumFields() {
		field := st.Field(i)
		if !field.Exported() {
			continue
		}
		key, skip := configKey(field.Name(), reflect.StructTag(st.Tag(i)).Get("config"))
		if skip {
			continue
		}
		read[key] = true
		fields = append(fields, fieldKey{field, key})
	}

	var unread []string
	for key := range data {
		if !read[key] {
			unread = append(unread, key)
		}
	}
	sort.Strings(unread)

	for _, f := range fields {
		value, present := data[f.key]
		if !present {
			if near := nearest(f.key, unread); near != "" {
				v.report(v.fset.Position(f.field.Pos()), "config", "field %s reads %q, which %s does not set: it sets %q, which no field reads",
					f.field.Name(), prefix+"."+f.key, file, prefix+"."+near)
			}
			continue
		}
		if inner, ok := f.field.Type().Underlying().(*types.Struct); ok && !isDuration(f.field.Type()) {
			if m, ok := value.(map[string]any); ok {
				v.sectionFields(inner, prefix+"."+f.key, m, file)
			}
		}
	}
}

// configKey mirrors the config package's parseConfigTag.
func configKey(fieldName, tag string) (string, bool) {
	if tag == "-" {
		return "", true
	}
	name, _, _ := strings.Cut(tag, ",")
	if name == "" {
		name = configSnakeCase(fieldName)
	}
	return name, false
}

// configSnakeCase mirrors the config package's snakeCase: URL is "url",
// MaxIdleConns is "max_idle_conns".
func configSnakeCase(name string) string {
	runes := []rune(name)
	var out strings.Builder
	for i, r := range runes {
		if unicode.IsUpper(r) {
			startsWord := i > 0 && (unicode.IsLower(runes[i-1]) ||
				(i+1 < len(runes) && unicode.IsLower(runes[i+1]) && unicode.IsUpper(runes[i-1])))
			if startsWord {
				out.WriteByte('_')
			}
			out.WriteRune(unicode.ToLower(r))
			continue
		}
		out.WriteRune(r)
	}
	return out.String()
}

// lookup reads a dotted key from the files as written.
func (i *configIndex) lookup(key string) (any, bool) {
	current := any(i.data)
	for _, part := range strings.Split(key, ".") {
		m, ok := current.(map[string]any)
		if !ok {
			return nil, false
		}
		if current, ok = m[part]; !ok {
			return nil, false
		}
	}
	return current, true
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// nearest is the one candidate within two edits of name, or "" when
// there is none or more than one.
func nearest(name string, candidates []string) string {
	found := ""
	for _, candidate := range candidates {
		if candidate == name {
			return ""
		}
		limit := 2
		if len(name) <= 3 {
			limit = 1
		}
		if editDistance(name, candidate) <= limit {
			if found != "" {
				return ""
			}
			found = candidate
		}
	}
	return found
}

func editDistance(a, b string) int {
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(b)]
}
