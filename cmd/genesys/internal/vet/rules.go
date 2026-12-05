package vet

import (
	"errors"
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"reflect"
	"strconv"

	"github.com/genesysflow/go-genesys/validation"
	"github.com/go-playground/validator/v10"
)

const (
	validationPath = frameworkPath + "/validation"
	rulePath       = validationPath + "/rule"
	playgroundPath = "github.com/go-playground/validator/v10"
)

// ruleUse is a validation tag, or a single rule name, that the validator
// will have to know.
type ruleUse struct {
	pos  token.Position
	tag  string
	what string // how the rule was written, for the message
}

// structTags records the validate tags of a struct type's fields.
func (w *walker) structTags(st *ast.StructType) {
	if st.Fields == nil {
		return
	}
	for _, field := range st.Fields.List {
		if field.Tag == nil {
			continue
		}
		raw, err := strconv.Unquote(field.Tag.Value)
		if err != nil {
			continue
		}
		tag, ok := reflect.StructTag(raw).Lookup("validate")
		if !ok || tag == "" || tag == "-" {
			continue
		}
		w.v.ruleUses = append(w.v.ruleUses, ruleUse{pos: w.pos(field.Tag), tag: tag, what: "validate tag"})
	}
}

// ruleCall records a rule a call names - rule.Custom("slug") - or one a
// call registers - RegisterValidation("slug", fn) - and reports whether
// it was one of them.
func (w *walker) ruleCall(call *ast.CallExpr, c callee) bool {
	arg := func(i int) (string, bool) {
		if i >= len(call.Args) {
			return "", false
		}
		return w.stringValue(call.Args[i])
	}
	switch {
	case c.is(rulePath, "", "Custom"):
		if name, ok := arg(0); ok {
			w.v.ruleUses = append(w.v.ruleUses, ruleUse{pos: w.pos(call.Args[0]), tag: name, what: "rule.Custom"})
		}
	case c.is(validationPath, "Validator", "ValidateValue"):
		if tag, ok := arg(1); ok {
			w.v.ruleUses = append(w.v.ruleUses, ruleUse{pos: w.pos(call.Args[1]), tag: tag, what: "ValidateValue"})
		}
	case c.is(validationPath, "Validator", "RegisterValidation"),
		c.is(playgroundPath, "Validate", "RegisterValidation", "RegisterValidationCtx", "RegisterAlias"):
		if name, ok := arg(0); ok {
			w.v.registeredRules[name] = true
		} else if w.v.rulesOpen == "" {
			w.v.rulesOpen = fmt.Sprintf("%s registers a validation rule under a name known only at run time", w.v.where(w.pos(call)))
		}
	default:
		return false
	}
	return true
}

// rulesMap records the rule strings of a Rules() map[string]string
// method's map literal: a form request's ProvidesRules.
func (w *walker) rulesMap(lit *ast.CompositeLit) {
	tv, ok := w.pkg.TypesInfo.Types[lit]
	if !ok {
		return
	}
	m, ok := tv.Type.Underlying().(*types.Map)
	if !ok || !isString(m.Key()) || !isString(m.Elem()) {
		return
	}
	inRules := false
	for i := len(w.stack) - 1; i >= 0; i-- {
		if fn, ok := w.stack[i].(*ast.FuncDecl); ok {
			inRules = fn.Recv != nil && fn.Name.Name == "Rules"
			break
		}
	}
	if !inRules {
		return
	}
	for _, elt := range lit.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		if tag, ok := w.stringValue(kv.Value); ok && tag != "" {
			w.v.ruleUses = append(w.v.ruleUses, ruleUse{pos: w.pos(kv.Value), tag: tag, what: "Rules()"})
		}
	}
}

func isString(t types.Type) bool {
	basic, ok := t.Underlying().(*types.Basic)
	return ok && basic.Kind() == types.String
}

// checkRules asks the validator itself - go-playground's rules, the
// framework's, and a stand-in for each one the module registers - whether
// every rule a tag or rule.Custom names exists. An unknown one panics on
// the first request that validates it.
func (v *vetter) checkRules() {
	if len(v.ruleUses) == 0 {
		return
	}
	if v.rulesOpen != "" {
		v.skip("validation rules: %s, so a rule that looks undefined may not be", v.rulesOpen)
		return
	}
	oracle := validation.New()
	for name := range v.registeredRules {
		if err := oracle.RegisterValidation(name, func(validator.FieldLevel) bool { return true }); err != nil {
			v.skip("validation rules: %q cannot be registered (%v), so the rules are not checked", name, err)
			return
		}
	}
	for _, u := range v.ruleUses {
		var unknown *validation.UnknownRuleError
		if err := oracle.CheckTag(u.tag); errors.As(err, &unknown) {
			v.report(u.pos, "rule", "%s names validation rule %q, which is not go-playground's, the framework's, or registered with RegisterValidation", u.what, unknown.Name)
		}
	}
}
