package http

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"time"
	"unicode"

	"github.com/genesysflow/go-genesys/validation"
)

// jsonFieldFailures explains why a JSON body did not bind into T as
// validation failures, one per field that holds the wrong kind of value -
// "garbage" for a *time.Time, a string for an int - filed under the name
// the client sent it by. It returns nil when the body is not a JSON
// object at all, or when no field can be blamed: that stays a 400.
//
// encoding/json names the field of a type mismatch but not of a value
// its UnmarshalJSON refused (a time that does not parse), and stops at
// the first of those; so on this failure path each of the body's keys is
// decoded on its own into its field's type, to name every bad one.
func jsonFieldFailures(ctx *Context, t reflect.Type, bindErr error, validator *validation.Validator) map[string][]string {
	if !strings.Contains(strings.ToLower(string(ctx.FiberCtx().Request().Header.ContentType())), "json") {
		return nil
	}
	body := ctx.FiberCtx().Body()
	if !json.Valid(body) {
		return nil
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(body, &object); err != nil {
		return nil // valid JSON, but not an object
	}

	fields := jsonFields(t)
	failures := map[string][]string{}
	for key, raw := range object {
		field, ok := fields[key]
		if !ok {
			// encoding/json matches a key to a field ignoring case.
			for name, candidate := range fields {
				if strings.EqualFold(name, key) {
					field, key, ok = candidate, name, true
					break
				}
			}
		}
		if !ok {
			continue
		}
		if err := field.decode(raw); err != nil {
			name, kind := key, describeJSONFailure(err)
			var typeErr *json.UnmarshalTypeError
			if errors.As(err, &typeErr) {
				if inner := strings.TrimPrefix(strings.TrimPrefix(typeErr.Field, "v"), "."); inner != "" {
					name = key + "." + inner
				}
			}
			failures[name] = append(failures[name], validator.AttributeName(name)+" "+kind)
		}
	}

	if len(failures) == 0 {
		var typeErr *json.UnmarshalTypeError
		if !errors.As(bindErr, &typeErr) || typeErr.Field == "" {
			return nil
		}
		failures[typeErr.Field] = []string{validator.AttributeName(typeErr.Field) + " " + describeJSONFailure(typeErr)}
	}
	return failures
}

// describeJSONFailure says what a value that failed to decode should
// have been.
func describeJSONFailure(err error) string {
	var parseErr *time.ParseError
	if errors.As(err, &parseErr) {
		return "must be a date in RFC 3339 format, as 2006-01-02T15:04:05Z"
	}
	var typeErr *json.UnmarshalTypeError
	if !errors.As(err, &typeErr) || typeErr.Type == nil {
		return "is not a valid value"
	}
	target := typeErr.Type
	for target.Kind() == reflect.Pointer {
		target = target.Elem()
	}
	if target == reflect.TypeFor[time.Time]() {
		return "must be a date in RFC 3339 format, as 2006-01-02T15:04:05Z"
	}
	switch target.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		// "number 300" into an int8 is an integer that does not fit;
		// "number 1.5" is not an integer at all.
		if number, ok := strings.CutPrefix(typeErr.Value, "number "); ok && !strings.ContainsAny(number, ".eE") {
			return "is out of range"
		}
		return "must be an integer"
	case reflect.Float32, reflect.Float64:
		return "must be a number"
	case reflect.Bool:
		return "must be true or false"
	case reflect.String:
		return "must be a string"
	case reflect.Slice, reflect.Array:
		return "must be a list"
	case reflect.Map, reflect.Struct:
		return "must be an object"
	}
	return "is not a valid value"
}

// jsonField is a field a JSON key decodes into: its type and its json
// tag's options, such as ",string".
type jsonField struct {
	typ     reflect.Type
	options string
}

// decode decodes raw as the request binder would decode it into the
// field, tag options included.
func (f jsonField) decode(raw json.RawMessage) error {
	tag := `json:"v"`
	if f.options != "" {
		tag = `json:"v,` + f.options + `"`
	}
	holder := reflect.StructOf([]reflect.StructField{{Name: "V", Type: f.typ, Tag: reflect.StructTag(tag)}})
	wrapped := make([]byte, 0, len(raw)+6)
	wrapped = append(append(append(wrapped, `{"v":`...), raw...), '}')
	return json.Unmarshal(wrapped, reflect.New(holder).Interface())
}

// jsonFields maps the keys encoding/json decodes into t's fields to those
// fields: a field's json name or its own, with an untagged embedded
// struct's fields promoted unless the outer struct has the name.
func jsonFields(t reflect.Type) map[string]jsonField {
	return jsonFieldsOf(t, map[reflect.Type]bool{})
}

// jsonFieldsOf is jsonFields, skipping an embedded struct already on the
// embedding path, so a type that embeds itself does not recurse forever.
func jsonFieldsOf(t reflect.Type, path map[reflect.Type]bool) map[string]jsonField {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	fields := map[string]jsonField{}
	if t.Kind() != reflect.Struct || path[t] {
		return fields
	}
	path[t] = true
	defer delete(path, t)
	var promoted []map[string]jsonField
	for i := range t.NumField() {
		field := t.Field(i)
		tag := field.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name, options, _ := strings.Cut(tag, ",")
		if !validJSONKey(name) {
			name = ""
		}
		if field.Anonymous && name == "" {
			inner := field.Type
			for inner.Kind() == reflect.Pointer {
				inner = inner.Elem()
			}
			if inner.Kind() == reflect.Struct {
				promoted = append(promoted, jsonFieldsOf(inner, path))
				continue
			}
		}
		if !field.IsExported() {
			continue
		}
		if name == "" {
			name = field.Name
		}
		fields[name] = jsonField{typ: field.Type, options: options}
	}
	for _, inner := range promoted {
		for name, field := range inner {
			if _, taken := fields[name]; !taken {
				fields[name] = field
			}
		}
	}
	return fields
}

// validJSONKey reports whether encoding/json accepts name as a field's
// name.
func validJSONKey(name string) bool {
	if name == "" {
		return false
	}
	for _, c := range name {
		switch {
		case strings.ContainsRune("!#$%&()*+-./:;<=>?@[]^_{|}~ ", c):
		case !unicode.IsLetter(c) && !unicode.IsDigit(c):
			return false
		}
	}
	return true
}
