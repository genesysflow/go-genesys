package config

import (
	"errors"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/genesysflow/go-genesys/contracts"
	"github.com/genesysflow/go-genesys/env"
)

// Section reads the configuration under key into a struct, so the rest of
// the application reads typed fields - cfg.URL, cfg.Debug - instead of
// repeating "app.url" and "app.debug" as strings a typo silently turns
// into "" and false:
//
//	type AppConfig struct {
//	    Name  string        `config:"name,required"`
//	    URL   string        `config:"url" default:"http://localhost:3000"`
//	    Debug bool          `config:"debug"`
//	    Grace time.Duration `config:"grace" default:"30s"`
//	    Mail  struct {
//	        From string `config:"from" env:"MAIL_FROM"`
//	    } `config:"mail"`
//	}
//
//	app, err := config.Section[AppConfig](cfg, "app")
//
// Each field reads the key its `config` tag names, or its name in
// snake_case. When the configuration has no value for it, the variable an
// `env` tag names is used, then a `default` tag. A field tagged
// `config:",required"` must end up with a value, and a value that cannot
// become the field's type - "yes" for an int, "5 minutes" for a duration -
// is an error rather than a zero. Every problem is reported at once.
//
// Supported field types: string, bool, the int, uint and float kinds,
// time.Duration (as "30s", or a number of seconds), []string (a list, or
// one comma-separated string), map[string]string, and nested structs. A
// field tagged `config:"-"` is left alone.
func Section[T any](cfg contracts.Config, key string) (T, error) {
	var section T
	value := reflect.ValueOf(&section).Elem()
	if value.Kind() != reflect.Struct {
		return section, fmt.Errorf("config: Section[%s]: a section is read into a struct", value.Type())
	}

	var problems []string
	decodeStruct(cfg, key, value, &problems)
	if len(problems) > 0 {
		return section, &SectionError{Type: value.Type().String(), Key: key, Problems: problems}
	}
	return section, nil
}

// MustSection is Section but panics, for bootstrap code.
func MustSection[T any](cfg contracts.Config, key string) T {
	section, err := Section[T](cfg, key)
	if err != nil {
		panic(err)
	}
	return section
}

// SectionError lists everything wrong with a configuration section.
type SectionError struct {
	Type     string
	Key      string
	Problems []string
}

func (e *SectionError) Error() string {
	return fmt.Sprintf("config: %q does not fit %s:\n  %s", e.Key, e.Type, strings.Join(e.Problems, "\n  "))
}

// Binding reads a configuration section into the container, for
// genesys.Configure().WithConfig. Build one with Bind.
type Binding interface {
	// Bind reads the section and binds it in the application's container.
	Bind(app contracts.Application) error
}

// Bind reads the section under key into a *T when the application starts,
// and binds it in the container, so providers and routes resolve the typed
// section instead of reading keys:
//
//	genesys.Configure().WithConfig(config.Bind[AppConfig]("app"))
//
//	settings := container.MustResolve[*AppConfig](app)
//
// A section that does not fit T stops the application at boot.
func Bind[T any](key string) Binding {
	return binding[T]{key: key}
}

type binding[T any] struct{ key string }

func (b binding[T]) Bind(app contracts.Application) error {
	section, err := Section[T](app.GetConfig(), b.key)
	if err != nil {
		return err
	}
	return app.InstanceType(&section)
}

var durationType = reflect.TypeFor[time.Duration]()

func decodeStruct(cfg contracts.Config, prefix string, value reflect.Value, problems *[]string) {
	structType := value.Type()
	for i := range structType.NumField() {
		field := structType.Field(i)
		if !field.IsExported() {
			continue
		}

		name, required, skip := parseConfigTag(field)
		if skip {
			continue
		}
		key := name
		if prefix != "" {
			key = prefix + "." + name
		}
		target := value.Field(i)

		if field.Type.Kind() == reflect.Struct && field.Type != durationType {
			// A scalar where the section belongs - `mail: off` - would
			// otherwise read as a section with nothing in it.
			raw := cfg.Get(key)
			if !isEmpty(raw) {
				if _, ok := raw.(map[string]any); !ok {
					*problems = append(*problems, fmt.Sprintf("%s: %q is not a section of settings", key, fmt.Sprint(raw)))
					continue
				}
			}
			// A required section must be written out, even when every
			// field in it has a default to fall back on.
			if required {
				if section, _ := raw.(map[string]any); len(section) == 0 {
					*problems = append(*problems, fmt.Sprintf("%s: is required", key))
					continue
				}
			}
			decodeStruct(cfg, key, target, problems)
			continue
		}

		raw := cfg.Get(key)
		if isEmpty(raw) {
			if name := field.Tag.Get("env"); name != "" {
				if fromEnv := env.Get(name, ""); fromEnv != "" {
					raw = fromEnv
				}
			}
		}
		if isEmpty(raw) {
			if fallback, ok := field.Tag.Lookup("default"); ok {
				raw = fallback
			}
		}
		if isEmpty(raw) {
			if required {
				*problems = append(*problems, fmt.Sprintf("%s: is required", key))
			}
			continue
		}

		if err := assign(target, raw); err != nil {
			*problems = append(*problems, fmt.Sprintf("%s: %v", key, err))
		}
	}
}

func parseConfigTag(field reflect.StructField) (name string, required, skip bool) {
	tag := field.Tag.Get("config")
	if tag == "-" {
		return "", false, true
	}
	parts := strings.Split(tag, ",")
	name = parts[0]
	for _, option := range parts[1:] {
		if option == "required" {
			required = true
		}
	}
	if name == "" {
		name = snakeCase(field.Name)
	}
	return name, required, false
}

func isEmpty(raw any) bool {
	if raw == nil {
		return true
	}
	s, ok := raw.(string)
	return ok && strings.TrimSpace(s) == ""
}

var errNotAMap = errors.New("expected a map")

func assign(target reflect.Value, raw any) error {
	if target.Type() == durationType {
		duration, err := toDuration(raw)
		if err != nil {
			return err
		}
		target.SetInt(int64(duration))
		return nil
	}

	switch target.Kind() {
	case reflect.String:
		target.SetString(fmt.Sprint(raw))

	case reflect.Bool:
		switch v := raw.(type) {
		case bool:
			target.SetBool(v)
		default:
			b, err := strconv.ParseBool(strings.TrimSpace(fmt.Sprint(raw)))
			if err != nil {
				return fmt.Errorf("%q is not a boolean", fmt.Sprint(raw))
			}
			target.SetBool(b)
		}

	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n, err := strconv.ParseInt(numeric(raw), 10, target.Type().Bits())
		if err != nil {
			return fmt.Errorf("%q is not a whole number that fits %s", fmt.Sprint(raw), target.Type())
		}
		target.SetInt(n)

	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		n, err := strconv.ParseUint(numeric(raw), 10, target.Type().Bits())
		if err != nil {
			return fmt.Errorf("%q is not a non-negative whole number that fits %s", fmt.Sprint(raw), target.Type())
		}
		target.SetUint(n)

	case reflect.Float32, reflect.Float64:
		f, err := strconv.ParseFloat(strings.TrimSpace(fmt.Sprint(raw)), target.Type().Bits())
		if err != nil {
			return fmt.Errorf("%q is not a number", fmt.Sprint(raw))
		}
		target.SetFloat(f)

	case reflect.Slice:
		if target.Type().Elem().Kind() != reflect.String {
			return fmt.Errorf("unsupported field type %s", target.Type())
		}
		var items []string
		switch v := raw.(type) {
		case []any:
			for _, item := range v {
				items = append(items, fmt.Sprint(item))
			}
		case []string:
			items = append(items, v...)
		default:
			for item := range strings.SplitSeq(fmt.Sprint(raw), ",") {
				if item = strings.TrimSpace(item); item != "" {
					items = append(items, item)
				}
			}
		}
		// Element by element, so a named string type - []Region - is
		// filled as readily as []string.
		out := reflect.MakeSlice(target.Type(), len(items), len(items))
		for i, item := range items {
			out.Index(i).SetString(item)
		}
		target.Set(out)

	case reflect.Map:
		if target.Type().Key().Kind() != reflect.String || target.Type().Elem().Kind() != reflect.String {
			return fmt.Errorf("unsupported field type %s", target.Type())
		}
		entries, ok := raw.(map[string]any)
		if !ok {
			return errNotAMap
		}
		out := reflect.MakeMapWithSize(target.Type(), len(entries))
		for k, v := range entries {
			out.SetMapIndex(reflect.ValueOf(k).Convert(target.Type().Key()), reflect.ValueOf(fmt.Sprint(v)).Convert(target.Type().Elem()))
		}
		target.Set(out)

	default:
		return fmt.Errorf("unsupported field type %s", target.Type())
	}
	return nil
}

// numeric renders a whole number YAML decoded as a float (1e3, 3000.0)
// without its fraction, so it parses as the integer it is.
func numeric(raw any) string {
	if f, ok := raw.(float64); ok && f == float64(int64(f)) {
		return strconv.FormatInt(int64(f), 10)
	}
	return strings.TrimSpace(fmt.Sprint(raw))
}

func toDuration(raw any) (time.Duration, error) {
	switch v := raw.(type) {
	case int:
		return secondsToDuration(float64(v), raw)
	case int64:
		return secondsToDuration(float64(v), raw)
	case float64:
		return secondsToDuration(v, raw)
	}
	text := strings.TrimSpace(fmt.Sprint(raw))
	if seconds, err := strconv.ParseFloat(text, 64); err == nil {
		return secondsToDuration(seconds, raw)
	}
	duration, err := time.ParseDuration(text)
	if err != nil {
		return 0, fmt.Errorf("%q is not a duration (30s, 5m, or a number of seconds)", text)
	}
	return duration, nil
}

// maxSeconds is the longest duration time.Duration holds, in seconds.
const maxSeconds = float64(math.MaxInt64) / float64(time.Second)

// secondsToDuration converts a number of seconds, refusing one too large
// for a time.Duration rather than letting it wrap around to a negative.
func secondsToDuration(seconds float64, raw any) (time.Duration, error) {
	if math.IsNaN(seconds) || math.Abs(seconds) >= maxSeconds {
		return 0, fmt.Errorf("%q seconds is longer than a duration can hold", fmt.Sprint(raw))
	}
	return time.Duration(seconds * float64(time.Second)), nil
}

// snakeCase turns a Go field name into a configuration key: URL is "url",
// MaxIdleConns is "max_idle_conns", FromAddress is "from_address".
func snakeCase(name string) string {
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
