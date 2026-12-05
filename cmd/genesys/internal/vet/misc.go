package vet

import (
	"go/ast"
	"go/token"
	"go/types"
	"slices"
	"strings"
	// The schedule check resolves timezones against the database Go
	// ships, so a host without zoneinfo does not flag every one of them.
	_ "time/tzdata"

	"github.com/genesysflow/go-genesys/schedule"
)

// typeArg is the i'th type argument a generic function call was
// instantiated with, or nil - for a type parameter too.
func (w *walker) typeArg(call *ast.CallExpr, c callee, i int) types.Type {
	if c.recv != "" {
		return nil
	}
	fun := ast.Unparen(call.Fun)
	if index, ok := fun.(*ast.IndexExpr); ok {
		fun = index.X
	}
	if index, ok := fun.(*ast.IndexListExpr); ok {
		fun = index.X
	}
	var ident *ast.Ident
	switch f := fun.(type) {
	case *ast.Ident:
		ident = f
	case *ast.SelectorExpr:
		ident = f.Sel
	default:
		return nil
	}
	args := w.pkg.TypesInfo.Instances[ident].TypeArgs
	if args == nil || i >= args.Len() {
		return nil
	}
	t := args.At(i)
	if _, isParam := t.(*types.TypeParam); isParam {
		return nil
	}
	return t
}

// --- schedule ----------------------------------------------------------

// scheduleMethods take a literal the schedule package parses when the
// event is defined, and reports only when it runs.
var scheduleMethods = []string{"Cron", "DailyAt", "WeeklyOn", "Between", "UnlessBetween", "Timezone"}

type scheduleUse struct {
	pos    token.Position
	method string
	args   []string
	at     []token.Position
}

func (w *walker) schedule(call *ast.CallExpr, c callee) {
	var indexes []int
	switch c.name {
	case "Cron", "DailyAt", "Timezone":
		indexes = []int{0}
	case "WeeklyOn":
		indexes = []int{1}
	case "Between", "UnlessBetween":
		indexes = []int{0, 1}
	}
	use := scheduleUse{pos: w.pos(call), method: c.name}
	for _, i := range indexes {
		if i >= len(call.Args) {
			return
		}
		value, ok := w.stringValue(call.Args[i])
		if !ok {
			return
		}
		use.args = append(use.args, value)
		use.at = append(use.at, w.pos(call.Args[i]))
	}
	w.v.schedules = append(w.v.schedules, use)
}

// checkSchedules runs each literal through the schedule package's own
// parsing, on an event of its own, and reports what running that event
// would.
func (v *vetter) checkSchedules() {
	for _, u := range v.schedules {
		event := schedule.New().Call(func() error { return nil })
		switch u.method {
		case "Cron":
			event.Cron(u.args[0])
		case "DailyAt":
			event.DailyAt(u.args[0])
		case "WeeklyOn":
			event.WeeklyOn(0, u.args[0])
		case "Between":
			event.Between(u.args[0], u.args[1])
		case "UnlessBetween":
			event.UnlessBetween(u.args[0], u.args[1])
		case "Timezone":
			event.Timezone(u.args[0])
		}
		if err := event.Run(); err != nil {
			v.report(u.at[0], "schedule", "%s", strings.TrimPrefix(err.Error(), "schedule: "))
		}
	}
}

// --- events ------------------------------------------------------------

// checkEvents checks the names listened for against those the module's
// events declare: a literal Name(), or the type name events.Emit uses.
func (v *vetter) checkEvents() {
	if len(v.listens) == 0 {
		return
	}
	if v.eventsOpen != "" {
		v.skip("event names: %s, so a name that looks undeclared may not be", v.eventsOpen)
		return
	}
	for _, u := range v.listens {
		if strings.Contains(u.name, "*") || v.eventNames[u.name] {
			continue // a pattern matches names this check does not enumerate
		}
		if i := strings.LastIndexByte(u.name, '.'); i > 0 && strings.Contains(u.name[:i], "/") && v.ownPkgs[u.name[:i]] == nil {
			continue // a type's name in a package outside the module
		}
		v.report(u.pos, "event", "no event in the module is named %q", u.name)
	}
}

// --- console -------------------------------------------------------------

// commandUse is a read of an option or argument inside a command's
// Handle, against what the same cli.Command literal declares.
type commandUse struct {
	command string
	method  string
	name    string
	pos     token.Position
	options map[string]bool // name -> takes a value
	args    map[string]bool
}

// compositeLit reads a cli.Command literal whose options and arguments
// are spelled out, and whose Handle is a function literal.
func (w *walker) compositeLit(lit *ast.CompositeLit) {
	tv, ok := w.pkg.TypesInfo.Types[lit]
	if !ok {
		return
	}
	named := namedOf(tv.Type)
	if named == nil || named.Obj().Pkg() == nil || named.Obj().Pkg().Path() != cliPath || named.Obj().Name() != "Command" {
		return
	}

	options := map[string]bool{"no-interaction": false}
	args := map[string]bool{}
	var handle *ast.FuncLit
	command := ""
	for _, elt := range lit.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			return
		}
		key, _ := kv.Key.(*ast.Ident)
		if key == nil {
			return
		}
		switch key.Name {
		case "Name":
			command, _ = w.stringValue(kv.Value)
		case "Options", "Arguments":
			list, ok := ast.Unparen(kv.Value).(*ast.CompositeLit)
			if !ok {
				return
			}
			for _, item := range list.Elts {
				fields, ok := item.(*ast.CompositeLit)
				if !ok {
					return
				}
				name, takesValue, ok := w.declaredFlag(fields)
				if !ok {
					return
				}
				if key.Name == "Options" {
					options[name] = takesValue
				} else {
					args[name] = true
				}
			}
		case "Handle":
			handle, _ = ast.Unparen(kv.Value).(*ast.FuncLit)
		}
	}
	if handle == nil || len(handle.Type.Params.List) != 1 || len(handle.Type.Params.List[0].Names) != 1 {
		return
	}
	ctx := w.pkg.TypesInfo.Defs[handle.Type.Params.List[0].Names[0]]
	if ctx == nil {
		return
	}

	var uses []commandUse
	open := false
	ast.Inspect(handle.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		c, ok := w.callee(call)
		if !ok || c.pkg != cliPath || c.recv != "Context" {
			return true
		}
		sel, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if ident, ok := ast.Unparen(sel.X).(*ast.Ident); !ok || w.pkg.TypesInfo.Uses[ident] != ctx {
			return true
		}
		if c.name == "Cobra" {
			open = true // flags may be added to the cobra command directly
			return true
		}
		if !slices.Contains([]string{"Option", "BoolOption", "IntOption", "Argument"}, c.name) || len(call.Args) != 1 {
			return true
		}
		if name, ok := w.stringValue(call.Args[0]); ok {
			uses = append(uses, commandUse{command: command, method: c.name, name: name, pos: w.pos(call.Args[0]), options: options, args: args})
		}
		return true
	})
	if !open {
		w.v.commands = append(w.v.commands, uses...)
	}
}

// declaredFlag reads the Name of a cli.Option or cli.Argument literal,
// and whether an option takes a value.
func (w *walker) declaredFlag(lit *ast.CompositeLit) (name string, takesValue, ok bool) {
	for _, elt := range lit.Elts {
		kv, isKV := elt.(*ast.KeyValueExpr)
		if !isKV {
			return "", false, false
		}
		key, _ := kv.Key.(*ast.Ident)
		if key == nil {
			return "", false, false
		}
		switch key.Name {
		case "Name":
			if name, ok = w.stringValue(kv.Value); !ok {
				return "", false, false
			}
		case "Default":
			value, known := w.stringValue(kv.Value)
			if !known {
				return "", false, false
			}
			takesValue = takesValue || value != ""
		case "TakesValue":
			tv := w.pkg.TypesInfo.Types[kv.Value]
			if tv.Value == nil {
				return "", false, false
			}
			takesValue = takesValue || tv.Value.String() == "true"
		}
	}
	return name, takesValue, ok
}

func (v *vetter) checkCommands() {
	for _, u := range v.commands {
		label := "the command"
		if u.command != "" {
			label = "the command \"" + u.command + "\""
		}
		if u.method == "Argument" {
			if !u.args[u.name] {
				v.report(u.pos, "option", "%s declares no argument %q", label, u.name)
			}
			continue
		}
		takesValue, declared := u.options[u.name]
		switch {
		case !declared:
			v.report(u.pos, "option", "%s declares no option --%s", label, u.name)
		case u.method == "BoolOption" && takesValue:
			v.report(u.pos, "option", "--%s takes a value, so c.BoolOption reads false for it: read it with c.Option", u.name)
		case u.method != "BoolOption" && !takesValue:
			v.report(u.pos, "option", "--%s is a switch, so c.%s reads it as empty: read it with c.BoolOption", u.name, u.method)
		}
	}
}
