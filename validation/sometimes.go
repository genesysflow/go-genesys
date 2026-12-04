package validation

import (
	"bytes"
	"encoding"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"
)

// Sometimes is a field a request may leave out, telling "not sent" apart
// from "sent as null" - what a PATCH, or an Inertia partial update, needs
// to know before it touches a column:
//
//	type UpdatePostRequest struct {
//	    Title   validation.Sometimes[string]  `json:"title"`
//	    DueDate validation.Sometimes[*string] `json:"due_date"`
//	}
//
//	func (r *UpdatePostRequest) Rules() validation.Rules {
//	    return validation.Rules{
//	        validation.Field(&r.Title, rule.Required(), rule.Between(3, 120)),
//	    }
//	}
//
//	if req.Title.Set {
//	    post.Title = req.Title.Value
//	}
//
// Typed rules skip a field that was not sent - Laravel's "sometimes" - and
// check the value of one that was; one sent as null is checked as nil, so
// Required refuses it. JSON, form and query input all bind into it; an
// empty form or query value counts as null, as Laravel's
// ConvertEmptyStringsToNull has it.
//
// Struct tags cannot tell absent from empty, so a `validate` tag on a
// Sometimes field is reported as a mistake: give it typed rules instead.
type Sometimes[T any] struct {
	// Value is what was sent; the zero value when it was not, or was null.
	Value T
	// Set reports whether the field was sent at all, null included.
	Set bool
	// Null reports whether it was sent as null.
	Null bool
}

// Of is a Sometimes that was sent with value.
func Of[T any](value T) Sometimes[T] { return Sometimes[T]{Value: value, Set: true} }

// Present reports whether the field was sent with a value - not left out,
// not null.
func (s Sometimes[T]) Present() bool { return s.Set && !s.Null }

// Get returns the value and whether it was sent with one.
func (s Sometimes[T]) Get() (T, bool) { return s.Value, s.Present() }

// IsZero reports whether the field was left out, so `json:",omitzero"`
// leaves it out again when the struct is encoded.
func (s Sometimes[T]) IsZero() bool { return !s.Set }

// UnmarshalJSON records that the field was sent; encoding/json calls it
// only for keys the body has.
func (s *Sometimes[T]) UnmarshalJSON(data []byte) error {
	var zero T
	s.Set, s.Value = true, zero
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		s.Null = true
		return nil
	}
	s.Null = false
	return json.Unmarshal(data, &s.Value)
}

// MarshalJSON encodes the value, or null when there is none.
func (s Sometimes[T]) MarshalJSON() ([]byte, error) {
	if !s.Present() {
		return []byte("null"), nil
	}
	return json.Marshal(s.Value)
}

// UnmarshalText binds a form or query value. An empty one is null.
func (s *Sometimes[T]) UnmarshalText(text []byte) error {
	var zero T
	s.Set, s.Null, s.Value = true, false, zero
	if len(bytes.TrimSpace(text)) == 0 {
		s.Null = true
		return nil
	}
	return bindText(reflect.ValueOf(&s.Value).Elem(), text)
}

// bindText sets target from a form or query value: through its
// UnmarshalText, as a string, or as JSON (numbers, booleans). A pointer
// gets a value allocated and bound the same way.
func bindText(target reflect.Value, text []byte) error {
	if target.Kind() == reflect.Pointer {
		value := reflect.New(target.Type().Elem())
		if err := bindText(value.Elem(), text); err != nil {
			return err
		}
		target.Set(value)
		return nil
	}
	if unmarshaler, ok := target.Addr().Interface().(encoding.TextUnmarshaler); ok {
		return unmarshaler.UnmarshalText(text)
	}
	if target.Kind() == reflect.String {
		target.SetString(string(text))
		return nil
	}
	if err := json.Unmarshal(text, target.Addr().Interface()); err != nil {
		return fmt.Errorf("%q is not a %s", text, target.Type())
	}
	return nil
}

// optional is what typed rules see of a Sometimes field.
type optional interface {
	// optionalValue is the value rules check - nil for null - and whether
	// the field was sent at all.
	optionalValue() (value any, sent bool)
}

func (s Sometimes[T]) optionalValue() (any, bool) {
	if !s.Set {
		return nil, false
	}
	if s.Null {
		return nil, true
	}
	return s.Value, true
}

var optionalType = reflect.TypeFor[optional]()

// sometimesTagChecks caches, per struct type, the mistake checkSometimesTags
// found in it, or nil.
var sometimesTagChecks sync.Map // reflect.Type -> error

// checkSometimesTags reports a Sometimes field carrying a `validate` tag -
// the tag would see a struct, not the value, and could not skip the field
// when it was left out - and a pointer to a Sometimes, which cannot tell
// a field left out from one sent as null.
func checkSometimesTags(t reflect.Type) error {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return nil
	}
	if cached, ok := sometimesTagChecks.Load(t); ok {
		err, _ := cached.(error)
		return err
	}
	var problems []string
	var err error
	for i := range t.NumField() {
		field := t.Field(i)
		if field.Type.Kind() == reflect.Pointer && field.Type.Elem().Implements(optionalType) {
			// Left out and sent as null both decode to a nil pointer.
			err = fmt.Errorf("validation: %s.%s is a pointer to a Sometimes, which is nil both when the field is left out and when it is sent as null; declare it as a validation.Sometimes value", t.Name(), field.Name)
			break
		}
		if field.Type.Implements(optionalType) && field.Tag.Get("validate") != "" {
			problems = append(problems, fmt.Sprintf("%s.%s", t.Name(), field.Name))
		}
	}
	if err == nil && len(problems) > 0 {
		err = fmt.Errorf("validation: %s %s a Sometimes field with a validate tag, which cannot tell a field left out from an empty one; give it typed rules with validation.Field instead",
			strings.Join(problems, ", "), map[bool]string{true: "is", false: "are each"}[len(problems) == 1])
	}
	sometimesTagChecks.Store(t, err)
	return err
}
