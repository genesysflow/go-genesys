package validation

import (
	"fmt"
	"reflect"
	"strings"

	"github.com/genesysflow/go-genesys/validation/rule"
)

// Rules are a form's typed rules, one Field per validated field. A form
// request returns them from Rules() in place of a map of rule strings:
//
//	func (r *StorePostRequest) Rules() validation.Rules {
//	    return validation.Rules{
//	        validation.Field(&r.Title, rule.Required(), rule.Between(3, 120)),
//	        validation.Field(&r.Body, rule.Required(), rule.Min(20)).As("post body"),
//	    }
//	}
//
// Fields are named by pointer, so a renamed field is a compile error and
// the name in the error bag is the one the client sent - its json or form
// tag - without being written out again.
type Rules []FieldRules

// FieldRules are the rules for one field. Build them with Field.
type FieldRules struct {
	field     reflect.Value // the pointer Field was given
	rules     []rule.Rule
	attribute string
}

// Field applies rules to the field ptr points at, which must be a field
// of the struct being validated - &r.Title, from a method on *Request.
func Field[T any](ptr *T, rules ...rule.Rule) FieldRules {
	if ptr == nil {
		panic("validation.Field: a nil pointer names no field")
	}
	return FieldRules{field: reflect.ValueOf(ptr), rules: rules}
}

// As names the field in messages - "post body" rather than "Body".
func (f FieldRules) As(attribute string) FieldRules {
	f.attribute = attribute
	return f
}

// compiled is a Rules value resolved against its struct.
type compiled struct {
	rules      map[string]string
	values     map[string]any // each field's value, under its client name
	messages   map[string]string
	attributes map[string]string
}

// compile names each field by finding its pointer among the target's
// fields, and renders the rules as the validator's tags.
func (rules Rules) compile(target any) compiled {
	root := reflect.ValueOf(target)
	if root.Kind() != reflect.Pointer || root.Elem().Kind() != reflect.Struct {
		panic(fmt.Sprintf("validation: typed rules validate a pointer to a struct, not %T", target))
	}

	out := compiled{
		rules:      make(map[string]string, len(rules)),
		values:     make(map[string]any, len(rules)),
		messages:   map[string]string{},
		attributes: map[string]string{},
	}
	for _, field := range rules {
		name, ok := fieldName(root.Elem(), field.field)
		if !ok {
			panic(fmt.Sprintf("validation.Field: the %s it was given is not a field of %T. "+
				"Declare Rules on the pointer receiver - func (r *%s) Rules() - so &r.Field points into the request being validated",
				field.field.Type(), target, root.Elem().Type().Name()))
		}

		// A Sometimes field left out of the request is not checked at
		// all; one sent is checked as its value, nil for null.
		if target := field.field.Elem(); target.Kind() == reflect.Pointer && target.IsNil() && target.Type().Implements(optionalType) {
			continue // a nil *Sometimes; checkSometimesTags refuses the shape
		}
		value := field.field.Elem().Interface()
		if opt, ok := value.(optional); ok {
			inner, sent := opt.optionalValue()
			if !sent {
				continue
			}
			value = inner
		}

		var tags []string
		if existing := out.rules[name]; existing != "" {
			tags = append(tags, existing)
		}
		for _, r := range field.rules {
			for _, check := range r.Checks() {
				tags = append(tags, check.Tag())
				if check.Message != "" {
					out.messages[name+"."+check.Name] = check.Message
				}
			}
		}
		out.rules[name] = strings.Join(tags, ",")
		out.values[name] = value
		if field.attribute != "" {
			out.attributes[name] = field.attribute
		}
	}
	return out
}

// fieldName finds the struct field ptr points at - by address and type,
// since a struct's first field shares the struct's address - and returns
// the name the validator files its errors under.
func fieldName(structValue reflect.Value, ptr reflect.Value) (string, bool) {
	address, typ := ptr.Pointer(), ptr.Type().Elem()
	structType := structValue.Type()

	for i := range structType.NumField() {
		field := structType.Field(i)
		value := structValue.Field(i)

		if field.Anonymous && field.Type.Kind() == reflect.Struct {
			if name, ok := fieldName(value, ptr); ok {
				return name, true
			}
		}
		if !field.IsExported() {
			continue
		}
		if value.Addr().Pointer() == address && field.Type == typ {
			return clientName(field), true
		}
	}
	return "", false
}

// clientName is the name the client sends a field by, the rule New's tag
// name function applies to struct validation.
func clientName(field reflect.StructField) string {
	for _, tag := range []string{"json", "form"} {
		name := strings.SplitN(field.Tag.Get(tag), ",", 2)[0]
		if name != "" && name != "-" {
			return name
		}
	}
	return field.Name
}

// ValidateRules checks target's fields against typed rules. Each field is
// checked as the Go value it holds - an int stays an int - and its
// failures are filed under the name the client sent it by.
func (v *Validator) ValidateRules(target any, rules Rules) *ValidationResult {
	c := rules.compile(target)
	return v.WithOverrides(c.messages, c.attributes).ValidateMap(c.values, c.rules)
}
