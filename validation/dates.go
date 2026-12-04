package validation

import (
	"fmt"
	"reflect"
	"time"

	"github.com/go-playground/validator/v10"
)

// The date rules - rule.Date, rule.After and rule.Before, or the tags
// date_format=2006-01-02, after=<RFC 3339> and before=<RFC 3339>. Unlike
// go-playground's datetime, which panics on anything but a string, they
// take a string or a time.Time (a pointer to either too).

var timeType = reflect.TypeFor[time.Time]()

// dateFormatRule passes a string that parses with the layout the
// parameter holds, and any time.Time: a value that decoded into one is a
// date already.
func dateFormatRule(fl validator.FieldLevel) bool {
	field := fl.Field()
	switch {
	case field.Kind() == reflect.String:
		_, err := time.Parse(fl.Param(), field.String())
		return err == nil
	case field.Type().ConvertibleTo(timeType):
		return true
	}
	return false
}

// dateLayouts are the layouts after and before read a string in.
var dateLayouts = []string{time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02"}

// dateCompareRule passes a date strictly after (or before) the moment
// the parameter holds, in RFC 3339.
func dateCompareRule(after bool) validator.Func {
	name := "before"
	if after {
		name = "after"
	}
	return func(fl validator.FieldLevel) bool {
		bound, err := time.Parse(time.RFC3339Nano, fl.Param())
		if err != nil {
			panic(fmt.Sprintf("validation: %s=%s: the parameter must be a time in RFC 3339 format, as 2006-01-02T15:04:05Z", name, fl.Param()))
		}
		value, ok := dateValue(fl.Field())
		if !ok {
			return false
		}
		if after {
			return value.After(bound)
		}
		return value.Before(bound)
	}
}

// dateValue reads a field as a time: a time.Time, or a string in one of
// dateLayouts.
func dateValue(field reflect.Value) (time.Time, bool) {
	switch {
	case field.Type().ConvertibleTo(timeType):
		return field.Convert(timeType).Interface().(time.Time), true
	case field.Kind() == reflect.String:
		for _, layout := range dateLayouts {
			if parsed, err := time.Parse(layout, field.String()); err == nil {
				return parsed, true
			}
		}
	}
	return time.Time{}, false
}
