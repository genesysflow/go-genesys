// Package rule builds validation rules as values rather than strings, so
// a misspelt rule or a missing parameter is a compile error:
//
//	func (r *StorePostRequest) Rules() validation.Rules {
//	    return validation.Rules{
//	        validation.Field(&r.Title, rule.Required(), rule.Between(3, 120)),
//	        validation.Field(&r.Slug, rule.Required(), rule.Max(140),
//	            rule.Unique(models.Posts, models.Posts.Slug)),
//	        validation.Field(&r.Body, rule.Required().Message("Write something."), rule.Min(20)),
//	    }
//	}
//
// Each rule is the validator's own - `rule.Max(120)` is the `max=120` a
// struct tag would carry - so messages, translations and the 422 body are
// the same either way. A value known only at run time, such as the row a
// uniqueness check ignores, is escaped so it can never be read as another
// rule.
package rule

import (
	"encoding/hex"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Rule is one or more validator checks on a field.
type Rule interface {
	// Checks lists the validator tags the rule stands for.
	Checks() []Check
}

// Check is one validator tag: its name, its parameter as the validator
// reads it, and a message replacing the default for this field.
type Check struct {
	Name    string
	Param   string
	Message string
}

// Tag renders the check as a validator tag, "max=120".
func (c Check) Tag() string {
	if c.Param == "" {
		return c.Name
	}
	return c.Name + "=" + c.Param
}

// Basic is a rule with no options beyond its message.
type Basic struct{ checks []Check }

// Checks implements Rule.
func (b Basic) Checks() []Check { return b.checks }

// Message replaces the rule's message for this field. :attribute, :value
// and :param are filled in as in any validation message.
func (b Basic) Message(message string) Basic {
	checks := make([]Check, len(b.checks))
	for i, check := range b.checks {
		check.Message = message
		checks[i] = check
	}
	return Basic{checks: checks}
}

func basic(name string, param ...string) Basic {
	check := Check{Name: name}
	if len(param) > 0 {
		check.Param = param[0]
	}
	return Basic{checks: []Check{check}}
}

func number[N int | int64 | float64](n N) string {
	switch v := any(n).(type) {
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	default:
		return fmt.Sprint(v)
	}
}

// Required fails an absent or empty value.
func Required() Basic { return basic("required") }

// Optional skips the field's other rules when it is empty - Laravel's
// nullable/sometimes.
func Optional() Basic { return basic("omitempty") }

// Min is a minimum: a string's or a list's length, or a number's value.
func Min[N int | int64 | float64](n N) Basic { return basic("min", number(n)) }

// Max is a maximum: a string's or a list's length, or a number's value.
func Max[N int | int64 | float64](n N) Basic { return basic("max", number(n)) }

// Between is Min and Max together.
func Between[N int | int64 | float64](min, max N) Basic {
	return Basic{checks: []Check{{Name: "min", Param: number(min)}, {Name: "max", Param: number(max)}}}
}

// Size is an exact length, or an exact value for a number.
func Size[N int | int64 | float64](n N) Basic { return basic("len", number(n)) }

// GreaterThan, AtLeast, LessThan and AtMost compare a number's value, or
// a string's or list's length.
func GreaterThan[N int | int64 | float64](n N) Basic { return basic("gt", number(n)) }

// AtLeast is >= n.
func AtLeast[N int | int64 | float64](n N) Basic { return basic("gte", number(n)) }

// LessThan is < n.
func LessThan[N int | int64 | float64](n N) Basic { return basic("lt", number(n)) }

// AtMost is <= n.
func AtMost[N int | int64 | float64](n N) Basic { return basic("lte", number(n)) }

// Email requires an email address.
func Email() Basic { return basic("email") }

// URL requires an absolute URL.
func URL() Basic { return basic("url") }

// UUID requires a UUID.
func UUID() Basic { return basic("uuid") }

// Alpha allows letters only.
func Alpha() Basic { return basic("alpha") }

// AlphaNum allows letters and digits only.
func AlphaNum() Basic { return basic("alphanum") }

// Numeric requires a number, written in a string or not.
func Numeric() Basic { return basic("numeric") }

// Boolean requires a boolean, or a string that reads as one.
func Boolean() Basic { return basic("boolean") }

// Prohibited fails any value at all.
//
// (A password confirmation has no typed rule: it compares the field with
// a sibling, which only the struct tag `validate:"confirmed"` can see.)
func Prohibited() Basic { return basic("prohibited") }

// In allows only the listed values.
func In[V ~string | ~int | ~int64](values ...V) Basic {
	if len(values) == 0 {
		panic("rule.In: list at least one allowed value")
	}
	quoted := make([]string, len(values))
	for i, value := range values {
		text := fmt.Sprint(value)
		if strings.Contains(text, "'") {
			panic(fmt.Sprintf("rule.In: %q: an allowed value cannot contain a single quote", text))
		}
		if text == "" || strings.ContainsAny(text, " \t") {
			text = "'" + text + "'"
		}
		quoted[i] = escape(text)
	}
	return basic("oneof", strings.Join(quoted, " "))
}

// Custom names a rule registered with Validator.RegisterValidation - the
// way to use an application's own rules among the typed ones. Its
// parameter is escaped like any other.
func Custom(name string, param ...string) Basic {
	if !identifier.MatchString(name) {
		panic(fmt.Sprintf("rule.Custom: %q is not a rule name", name))
	}
	if len(param) > 0 {
		return basic(name, escape(param[0]))
	}
	return basic(name)
}

// Date requires a date written in layout - Go's reference time, as in
// "2006-01-02" or time.RFC3339 - Laravel's date_format. A string field
// must parse with it; a time.Time field, which only decodes from a date,
// always passes.
//
//	validation.Field(&r.DueOn, rule.Optional(), rule.Date(time.DateOnly))
func Date(layout string) Basic {
	if layout == "" {
		panic("rule.Date: give a layout, such as time.DateOnly or time.RFC3339")
	}
	return basic("date_format", escape(layout))
}

// After requires a date strictly after t, Before one strictly before it:
// a time.Time field, or a string in RFC 3339, 2006-01-02T15:04:05,
// 2006-01-02 15:04:05 or 2006-01-02.
//
//	validation.Field(&r.ExpiresAt, rule.Optional(), rule.After(clock.Now()))
func After(t time.Time) Basic { return basic("after", t.UTC().Format(time.RFC3339Nano)) }

// Before requires a date strictly before t; see After.
func Before(t time.Time) Basic { return basic("before", t.UTC().Format(time.RFC3339Nano)) }

// Table is anything that names a table - a generated model descriptor
// such as models.Posts.
type Table interface {
	TableName() string
}

// Database is a unique or exists rule.
type Database struct {
	name, table, column string
	ignore              string
	ignoreColumn        string
	message             string
}

// Unique requires that no row of the table holds the value in column:
//
//	rule.Unique(models.Posts, models.Posts.Slug)
func Unique(table Table, column string) Database {
	return database("unique", table, column)
}

// Exists requires that a row of the table holds the value in column:
//
//	rule.Exists(models.Users, models.Users.ID)
func Exists(table Table, column string) Database {
	return database("exists", table, column)
}

func database(name string, table Table, column string) Database {
	t := table.TableName()
	if !identifier.MatchString(t) || !identifier.MatchString(column) {
		panic(fmt.Sprintf("rule.%s%s: %q.%q is not a table and column", strings.ToUpper(name[:1]), name[1:], t, column))
	}
	return Database{name: name, table: t, column: column}
}

// Ignore leaves out the row whose column holds value - the record being
// edited, which would otherwise collide with itself. The column is the
// primary key unless given:
//
//	rule.Unique(models.Posts, models.Posts.Slug).Ignore(current, models.Posts.Slug)
func (d Database) Ignore(value any, column ...string) Database {
	d.ignore = fmt.Sprint(value)
	d.ignoreColumn = "id"
	if len(column) > 0 {
		if !identifier.MatchString(column[0]) {
			panic(fmt.Sprintf("rule: Ignore: %q is not a column", column[0]))
		}
		d.ignoreColumn = column[0]
	}
	return d
}

// Message replaces the rule's message for this field.
func (d Database) Message(message string) Database {
	d.message = message
	return d
}

// Checks implements Rule.
func (d Database) Checks() []Check {
	param := d.table + "." + d.column
	if d.ignoreColumn != "" {
		// The ignored value comes from the request or the database, so it
		// is hex-encoded: a slug holding a dot or a comma must not split
		// the parameter.
		param += "." + HexPrefix + hex.EncodeToString([]byte(d.ignore)) + "." + d.ignoreColumn
	}
	return []Check{{Name: d.name, Param: param, Message: d.message}}
}

// HexPrefix marks a hex-encoded value in a unique rule's parameter.
const HexPrefix = "hex:"

var identifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// escape writes the separators the validator splits tags on in the form
// it turns back into them.
func escape(param string) string {
	return strings.NewReplacer(",", "0x2C", "|", "0x7C").Replace(param)
}
