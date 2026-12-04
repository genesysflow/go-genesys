package vet

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"sort"
	"strings"

	"github.com/genesysflow/go-genesys/auth"
)

const facadeGatePath = frameworkPath + "/facades/gate"

// policyBinding is a policy registered for a model: PolicyFor[M](&P{})
// or RegisterPolicy[M](gate, &P{}). Either is nil when vet cannot tell.
type policyBinding struct {
	model, policy types.Type
}

// abilityUse is an ability named by a string against a model value:
// ctx.Can("update", post), gate.Allows(user, "update", post).
type abilityUse struct {
	pos     token.Position
	ability string
	model   types.Type // the argument's static type
	fn      string
}

// abilityCall records a policy registration, a defined ability or an
// ability checked by name, and reports whether the call was one.
func (w *walker) abilityCall(call *ast.CallExpr, c callee) bool {
	v := w.v
	arg := func(i int) (string, bool) {
		if i >= len(call.Args) {
			return "", false
		}
		return w.stringValue(call.Args[i])
	}
	use := func(abilityAt, modelAt int, fn string) {
		ability, ok := arg(abilityAt)
		if !ok || modelAt >= len(call.Args) || call.Ellipsis.IsValid() {
			return
		}
		v.abilityUses = append(v.abilityUses, abilityUse{
			pos: w.pos(call.Args[abilityAt]), ability: ability,
			model: w.pkg.TypesInfo.TypeOf(call.Args[modelAt]), fn: fn,
		})
	}

	switch {
	case c.is(authPath, "", "PolicyFor"):
		v.policies = append(v.policies, policyBinding{model: w.typeArg(call, c, 0), policy: w.typeArg(call, c, 1)})
	case c.is(authPath, "", "RegisterPolicy"):
		binding := policyBinding{model: w.typeArg(call, c, 0)}
		if len(call.Args) >= 2 {
			if t := w.pkg.TypesInfo.TypeOf(call.Args[1]); t != nil && !types.IsInterface(t) {
				binding.policy = t
			}
		}
		v.policies = append(v.policies, binding)
	case c.is(authPath, "Gate", "Define"), c.is(facadeGatePath, "", "Define"):
		if name, ok := arg(0); ok {
			v.definedAbilities[name] = true
		} else if v.abilitiesOpen == "" {
			v.abilitiesOpen = fmt.Sprintf("%s defines an ability named at run time", v.where(w.pos(call)))
		}
	case c.is(httpPath, "Context", "Can", "Cannot", "Authorize"):
		use(0, 1, "ctx."+c.name)
	case c.is(authPath, "Gate", "Allows", "Denies", "Authorize"):
		use(1, 2, "Gate."+c.name)
	case c.is(facadeGatePath, "", "Allows", "Denies", "Authorize"):
		use(1, 2, "gate."+c.name)
	default:
		return false
	}
	return true
}

// checkAbilities checks an ability named by a string against the methods
// of the one policy registered for the model it is checked on - the gate
// answers from that policy, and an ability it does not have is denied as
// though the user may not. Only a model with exactly one policy type
// registered, by a literal model and policy, is checked; an ability
// Gate.Define registers by that name is the gate's own and is left alone.
func (v *vetter) checkAbilities() {
	if len(v.abilityUses) == 0 {
		return
	}
	if v.abilitiesOpen != "" {
		v.skip("gate abilities: %s, so an ability that looks unknown may not be", v.abilitiesOpen)
		return
	}
	policies := map[string]types.Type{} // model type string -> policy
	conflicted := map[string]bool{}
	for _, b := range v.policies {
		if b.model == nil || b.policy == nil {
			v.skip("gate abilities: a policy is registered for a model or with a policy vet cannot name, so abilities are not checked")
			return
		}
		key := types.TypeString(deref(b.model), nil)
		if existing, ok := policies[key]; ok && !types.Identical(existing, b.policy) {
			conflicted[key] = true
		}
		policies[key] = b.policy
	}

	for _, u := range v.abilityUses {
		if u.model == nil || v.definedAbilities[u.ability] {
			continue
		}
		key := types.TypeString(deref(u.model), nil)
		policy, ok := policies[key]
		if !ok || conflicted[key] {
			continue
		}
		abilities, ok := policyAbilities(policy)
		if !ok {
			continue
		}
		if abilities[auth.NormalizeAbility(u.ability)] {
			continue
		}
		names := make([]string, 0, len(abilities))
		for name := range abilities {
			names = append(names, name)
		}
		sort.Strings(names)
		v.report(u.pos, "ability", "%s checks ability %q, which %s - the policy registered for %s - does not answer (it answers %s)",
			u.fn, u.ability, types.TypeString(policy, relativeToPackage), types.TypeString(deref(u.model), relativeToPackage), strings.Join(names, ", "))
	}
}

// policyAbilities lists the abilities a policy answers, as the gate
// names them: each method returning a bool whose first parameter is an
// auth.Authenticatable. A method name the gate would name differently
// than vet can (one with an underscore) makes the answer unknown.
func policyAbilities(policy types.Type) (map[string]bool, bool) {
	abilities := map[string]bool{}
	methods := types.NewMethodSet(policy)
	for i := range methods.Len() {
		fn, ok := methods.At(i).Obj().(*types.Func)
		if !ok || !fn.Exported() {
			continue
		}
		sig := fn.Type().(*types.Signature)
		if sig.Results().Len() != 1 || !isBool(sig.Results().At(0).Type()) {
			continue
		}
		if sig.Params().Len() < 1 || !isAuthenticatable(sig.Params().At(0).Type()) {
			continue
		}
		if strings.Contains(fn.Name(), "_") {
			return nil, false
		}
		abilities[auth.NormalizeAbility(fn.Name())] = true
	}
	return abilities, len(abilities) > 0
}

func isBool(t types.Type) bool {
	basic, ok := t.Underlying().(*types.Basic)
	return ok && basic.Kind() == types.Bool
}

func isAuthenticatable(t types.Type) bool {
	named, ok := t.(*types.Named)
	return ok && named.Obj().Pkg() != nil && named.Obj().Pkg().Path() == authPath && named.Obj().Name() == "Authenticatable"
}

func deref(t types.Type) types.Type {
	if p, ok := t.(*types.Pointer); ok {
		return p.Elem()
	}
	return t
}

// relativeToPackage prints a type by its package's name alone.
func relativeToPackage(p *types.Package) string { return p.Name() }
