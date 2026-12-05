package database

import (
	"database/sql"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/genesysflow/go-genesys/support"
	"github.com/jinzhu/inflection"
)

// Model is the base struct to embed in database models:
//
//	type User struct {
//	    database.Model
//	    Name  string `db:"name" json:"name"`
//	    Email string `db:"email" json:"email"`
//	}
//
// It provides the primary key and timestamp columns managed by the ORM.
type Model struct {
	ID        int64     `db:"id" json:"id"`
	CreatedAt time.Time `db:"created_at" json:"created_at"`
	UpdatedAt time.Time `db:"updated_at" json:"updated_at"`

	// original holds the column values as last read from or written to
	// the database, powering IsDirty/GetDirty and partial updates.
	original map[string]any

	// pristine stands in for original on a model read from the
	// database: a pointer to a copy of the model as it was scanned. Most
	// rows read are never asked what changed, and one copy of the struct
	// costs far less than boxing every column into a map. The map is
	// built from it only when asked for. At most one of the two is set.
	pristine any
}

// originalHolder is implemented by *Model and promoted to every model
// that embeds it, giving the ORM a place to stash the pristine copy.
type originalHolder interface {
	getOriginal() map[string]any
	setOriginal(map[string]any)
	getPristine() any
	setPristine(any)
}

// getOriginal returns the synced column values. A model holding a
// pristine copy gets a map built from it on each call, so reading a
// model's history never writes to the model.
func (m *Model) getOriginal() map[string]any {
	if m.pristine != nil {
		meta, err := metaFor(reflect.TypeOf(m.pristine))
		if err != nil {
			return nil
		}
		return meta.values(reflect.ValueOf(m.pristine), false)
	}
	return m.original
}

func (m *Model) setOriginal(values map[string]any) { m.original, m.pristine = values, nil }
func (m *Model) getPristine() any                  { return m.pristine }
func (m *Model) setPristine(snapshot any)          { m.original, m.pristine = nil, snapshot }

// setPristineColumn sets one column on a pristine copy, finding it by
// name in the copy's own type: the Model holding the copy may have been
// reached through a different type (&user.Model, or a Model copied into
// another struct), whose field indexes would not fit it. It reports
// false, changing nothing, when the copy has no such column or its field
// cannot hold the value.
func setPristineColumn(pristine any, column string, value any) bool {
	meta, err := metaFor(reflect.TypeOf(pristine))
	if err != nil {
		return false
	}
	f, ok := meta.byCol[column]
	if !ok {
		return false
	}
	field := reflect.ValueOf(pristine).Elem().FieldByIndex(f.index)
	v := reflect.ValueOf(value)
	if !v.Type().AssignableTo(field.Type()) {
		return false
	}
	field.Set(v)
	return true
}

// ServerOwned is implemented by *Model and promoted to every model that
// embeds it. It marks the columns the database owns - the primary key
// and the timestamps - which a request must never be able to choose.
//
// http.Bind resets them after binding, so filling a model straight from
// a request body cannot hand a client someone else's row.
type ServerOwned interface {
	// ResetServerOwned clears the columns the server assigns.
	ResetServerOwned()
}

// ResetServerOwned clears the id and timestamps.
func (m *Model) ResetServerOwned() {
	m.ID = 0
	m.CreatedAt = time.Time{}
	m.UpdatedAt = time.Time{}
}

// SoftDeletes adds a deleted_at column to a model, switching the ORM to
// soft deletion: Delete marks the row instead of removing it, and queries
// exclude trashed rows unless WithTrashed/OnlyTrashed is used.
//
//	type User struct {
//	    database.Model
//	    database.SoftDeletes
//	    Name string `db:"name"`
//	}
type SoftDeletes struct {
	DeletedAt *time.Time `db:"deleted_at" json:"deleted_at,omitempty"`
}

// TableNamer lets a model override its inferred table name.
type TableNamer interface {
	TableName() string
}

// ConnectionNamer lets a model choose a non-default connection.
type ConnectionNamer interface {
	ConnectionName() string
}

type fieldMeta struct {
	column    string
	index     []int
	cast      string // "", "json", or "encrypted" (see casts.go)
	assign    assignKind
	isPK      bool
	isCreated bool
	isUpdated bool
	isDeleted bool
}

type modelMeta struct {
	table       string
	fields      []fieldMeta
	byCol       map[string]*fieldMeta
	pkIndex     int // index into fields, -1 when absent
	softDeletes bool

	// copySnapshot reports whether a scanned row's dirty-tracking
	// snapshot can be a copy of the struct (see Model.pristine). A JSON
	// cast rules it out: its snapshot is the value marshalled at read
	// time, and a copy shares the live map or slice, so an in-place
	// change would show up on both sides and never read as dirty.
	copySnapshot bool
}

// maxUnmappedSnapshotBytes is how much of a model's struct may lie outside
// its columns before a fetched row's snapshot is a column map rather than
// a copy (see modelMeta.copySnapshot). It leaves room for the embedded
// Model's own bookkeeping and a dozen relation fields.
const maxUnmappedSnapshotBytes = 512

var metaCache sync.Map // reflect.Type -> *modelMeta

// metaFor builds (and caches) column metadata for a model type.
func metaFor(t reflect.Type) (*modelMeta, error) {
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return nil, fmt.Errorf("database: model must be a struct, got %s", t.Kind())
	}

	if cached, ok := metaCache.Load(t); ok {
		return cached.(*modelMeta), nil
	}

	meta := &modelMeta{
		table:   inferTableName(t),
		byCol:   make(map[string]*fieldMeta),
		pkIndex: -1,
	}
	collectFields(t, nil, meta)

	meta.copySnapshot = true
	for i := range meta.fields {
		f := &meta.fields[i]
		meta.byCol[f.column] = f
		if f.isPK {
			meta.pkIndex = i
		}
		if f.isDeleted {
			meta.softDeletes = true
		}
		if f.cast == castJSON {
			meta.copySnapshot = false
		}
	}
	if meta.copySnapshot {
		// A copy carries everything inline in the struct, columns or not.
		// Slices, maps, pointers and relations add only their headers, but
		// a large inline field that is not a column - a fixed-size buffer
		// tagged db:"-" - would be held twice for every row read. Past a
		// small allowance the column map is the smaller snapshot.
		mapped := uintptr(0)
		for i := range meta.fields {
			mapped += t.FieldByIndex(meta.fields[i].index).Type.Size()
		}
		meta.copySnapshot = t.Size()-mapped <= maxUnmappedSnapshotBytes
	}

	metaCache.Store(t, meta)
	return meta, nil
}

// collectFields walks the struct type, flattening embedded structs.
func collectFields(t reflect.Type, parentIndex []int, meta *modelMeta) {
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		if field.PkgPath != "" {
			continue // unexported
		}
		index := append(append([]int(nil), parentIndex...), i)

		if field.Anonymous && field.Type.Kind() == reflect.Struct && field.Tag.Get("db") == "" {
			collectFields(field.Type, index, meta)
			continue
		}

		tag := field.Tag.Get("db")
		column, cast := tag, ""
		if idx := strings.Index(tag, ","); idx >= 0 {
			column, cast = tag[:idx], strings.TrimSpace(tag[idx+1:])
		}
		if column == "-" {
			continue
		}
		if field.Tag.Get("rel") != "" {
			continue // relation fields are loaded separately, never columns
		}
		if column == "" {
			column = support.ToSnakeCase(field.Name)
		}
		switch cast {
		case "", castJSON:
		case castEncrypted:
			if field.Type.Kind() != reflect.String {
				panic(fmt.Sprintf("database: %s.%s: the encrypted cast needs a string field", t.Name(), field.Name))
			}
		default:
			panic(fmt.Sprintf("database: %s.%s: unknown cast %q (want json or encrypted)", t.Name(), field.Name, cast))
		}

		// Shadowed columns: the shallower field wins (an outer field
		// overrides an embedded one, like encoding/json). Embedded
		// structs are walked first, so on conflict the outer field must
		// replace the recorded index, not be skipped.
		if existing, exists := findField(meta, column); exists {
			if len(index) < len(existing.index) {
				existing.index = index
				existing.assign = assignKindFor(field.Type) // the winner's type, not the shadowed one's
			}
			continue
		}

		meta.fields = append(meta.fields, fieldMeta{
			column:    column,
			index:     index,
			cast:      cast,
			assign:    assignKindFor(field.Type),
			isPK:      column == "id",
			isCreated: column == "created_at",
			isUpdated: column == "updated_at",
			isDeleted: column == "deleted_at",
		})
	}
}

func findField(meta *modelMeta, column string) (*fieldMeta, bool) {
	for i := range meta.fields {
		if meta.fields[i].column == column {
			return &meta.fields[i], true
		}
	}
	return nil, false
}

// inferTableName derives the table name from the struct name: User -> users,
// BlogPost -> blog_posts. Models can override via TableName().
func inferTableName(t reflect.Type) string {
	if namer, ok := reflect.New(t).Interface().(TableNamer); ok {
		return namer.TableName()
	}
	return inflection.Plural(support.ToSnakeCase(t.Name()))
}

// TableNameFor returns the table a model type maps to.
func TableNameFor[T any]() string {
	meta, err := metaFor(reflect.TypeOf((*T)(nil)).Elem())
	if err != nil {
		panic(err)
	}
	return meta.table
}

// TableNameOf returns the table a value's model maps to, where
// TableNameFor needs a type. A polymorphic column is written from an
// interface, where the concrete type is only known at runtime.
func TableNameOf(value any) (string, error) {
	if value == nil {
		return "", fmt.Errorf("database: cannot name the table of a nil value")
	}

	typ := reflect.TypeOf(value)
	for typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	if typ.Kind() != reflect.Struct {
		return "", fmt.Errorf("database: %s is not a model", typ)
	}

	meta, err := metaFor(typ)
	if err != nil {
		return "", err
	}
	return meta.table, nil
}

// values extracts column -> value pairs from a model, optionally skipping
// the primary key (for inserts with auto-increment ids).
func (m *modelMeta) values(v reflect.Value, skipPK bool) map[string]any {
	for v.Kind() == reflect.Pointer {
		v = v.Elem()
	}
	out := make(map[string]any, len(m.fields))
	for _, f := range m.fields {
		if skipPK && f.isPK {
			continue
		}
		value := v.FieldByIndex(f.index).Interface()
		if f.cast == castJSON {
			// Deterministic serialized form: dirty comparison and the
			// written column value are the same string.
			value = marshalJSONCast(v.Type(), f, value)
		}
		// Encrypted fields stay plaintext here (ciphertexts differ on
		// every encryption, which would break dirty tracking); write
		// paths encrypt via encryptWriteValues.
		out[f.column] = value
	}
	return out
}

// scanRowsInto scans all rows into a slice of T using column metadata.
func scanRowsInto[T any](rows *sql.Rows) ([]T, error) {
	slice, err := scanRowsIntoType(rows, reflect.TypeOf((*T)(nil)).Elem())
	if err != nil {
		return nil, err
	}
	return slice.Interface().([]T), nil
}

// scanRowsIntoType is the reflection core of scanRowsInto: it scans all
// rows into an addressable slice of the given struct type, letting the
// relation loader work with types only known at runtime.
func scanRowsIntoType(rows *sql.Rows, structType reflect.Type) (reflect.Value, error) {
	defer rows.Close()

	results := reflect.New(reflect.SliceOf(structType)).Elem()

	meta, err := metaFor(structType)
	if err != nil {
		return results, err
	}

	columns, err := rows.Columns()
	if err != nil {
		return results, err
	}

	// Columns are matched to fields once for the result set rather than
	// once per row; nil marks a column the model does not map.
	fields := make([]*fieldMeta, len(columns))
	for i, column := range columns {
		fields[i] = meta.byCol[column]
	}
	tracksOriginal := reflect.PointerTo(structType).Implements(originalHolderType)

	// One scan buffer serves every row: Scan overwrites each destination,
	// and database/sql hands *any destinations their own copy of the
	// driver's bytes, so nothing read from one row aliases the next.
	values := make([]any, len(columns))
	pointers := make([]any, len(columns))
	for i := range values {
		pointers[i] = &values[i]
	}

	n := 0
	for rows.Next() {
		if err := rows.Scan(pointers...); err != nil {
			return results, err
		}

		// Each row is decoded straight into its place in the result
		// slice, not into a separate struct that is then copied in.
		results.Grow(1)
		results.SetLen(n + 1)
		item := results.Index(n)
		item.SetZero()

		for i, field := range fields {
			if field == nil {
				continue
			}
			var err error
			if field.cast != "" {
				err = assignCastValue(item.FieldByIndex(field.index), values[i], field.cast)
			} else {
				err = field.assignValue(item.FieldByIndex(field.index), values[i])
			}
			if err != nil {
				results.SetLen(n) // a row that failed to decode is not a result
				return results, fmt.Errorf("database: column %q: %w", columns[i], err)
			}
		}
		if tracksOriginal {
			holder := item.Addr().Interface().(originalHolder)
			if meta.copySnapshot {
				pristine := reflect.New(structType)
				pristine.Elem().Set(item)
				holder.setPristine(pristine.Interface())
			} else {
				holder.setOriginal(meta.values(item, false))
			}
		}
		n++
	}
	return results, rows.Err()
}

var (
	originalHolderType = reflect.TypeFor[originalHolder]()
	scannerType        = reflect.TypeFor[sql.Scanner]()
	timeType           = reflect.TypeFor[time.Time]()
	nullTimeType       = reflect.TypeFor[sql.NullTime]()
)

// assignKind says how a scanned value reaches a field. The common cases
// - the driver returned exactly the field's kind - are set directly;
// everything else takes assignValue's general conversion.
type assignKind uint8

const (
	assignGeneral assignKind = iota
	assignTime
	assignString
	assignInt
	assignBool
	assignFloat
)

// assignKindFor picks the direct path for a field type, if it has one. A
// type implementing sql.Scanner always takes the general path, which
// gives Scan the value - even when its kind would allow a direct set.
func assignKindFor(t reflect.Type) assignKind {
	if t == timeType {
		return assignTime
	}
	if reflect.PointerTo(t).Implements(scannerType) {
		return assignGeneral
	}
	switch t.Kind() {
	case reflect.String:
		return assignString
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return assignInt
	case reflect.Bool:
		return assignBool
	case reflect.Float32, reflect.Float64:
		return assignFloat
	}
	return assignGeneral
}

// assignValue sets a scanned value on the field, taking the field's
// direct path when the value is of the type that path expects. Each
// direct set stores exactly what assignValue's conversion would have.
func (f *fieldMeta) assignValue(field reflect.Value, value any) error {
	switch f.assign {
	case assignTime:
		if v, ok := value.(time.Time); ok {
			*field.Addr().Interface().(*time.Time) = v
			return nil
		}
	case assignString:
		switch v := value.(type) {
		case string:
			field.SetString(v)
			return nil
		case []byte:
			field.SetString(string(v))
			return nil
		}
	case assignInt:
		if v, ok := value.(int64); ok {
			field.SetInt(v)
			return nil
		}
	case assignBool:
		switch v := value.(type) {
		case bool:
			field.SetBool(v)
			return nil
		case int64:
			field.SetBool(v != 0)
			return nil
		}
	case assignFloat:
		if v, ok := value.(float64); ok {
			field.SetFloat(v)
			return nil
		}
	}
	return assignValue(field, value)
}

// timeFormats are the layouts tried when a driver returns timestamps as text.
// The last is Go's time.String() form, which SQLite connections wrote
// before they were given _time_format=sqlite: databases still hold rows
// in it, so it stays readable (parseTimeText drops a monotonic suffix).
var timeFormats = []string{
	time.RFC3339Nano,
	time.RFC3339,
	"2006-01-02 15:04:05.999999999-07:00",
	"2006-01-02 15:04:05.999999999",
	"2006-01-02 15:04:05",
	"2006-01-02",
	"2006-01-02 15:04:05.999999999 -0700 MST",
}

// parseTimeText parses a timestamp a driver returned as text.
func parseTimeText(v string) (time.Time, bool) {
	// time.String() appends the monotonic clock reading (" m=+0.401")
	// to a time that carries one; it is not part of the instant.
	if i := strings.Index(v, " m="); i > 0 {
		v = v[:i]
	}
	for _, layout := range timeFormats {
		if parsed, err := time.Parse(layout, v); err == nil {
			return parsed, true
		}
	}
	return time.Time{}, false
}

// assignValue assigns a driver value to a struct field, converting between
// the loosely-typed values drivers return and the field's static type.
func assignValue(field reflect.Value, value any) error {
	if value == nil {
		field.SetZero()
		return nil
	}
	if b, ok := value.([]byte); ok {
		value = string(b)
	}

	// time.Time fields
	if field.Type() == timeType {
		switch v := value.(type) {
		case time.Time:
			field.Set(reflect.ValueOf(v))
			return nil
		case string:
			if parsed, ok := parseTimeText(v); ok {
				field.Set(reflect.ValueOf(parsed))
				return nil
			}
			return fmt.Errorf("cannot parse time %q", v)
		case int64:
			field.Set(reflect.ValueOf(time.Unix(v, 0)))
			return nil
		}
	}

	// sql.NullTime cannot scan text itself; give it the parsed time.
	if text, ok := value.(string); ok && field.Type() == nullTimeType {
		if parsed, ok := parseTimeText(text); ok {
			value = parsed
		}
	}

	// sql.Null* and other Scanner fields
	if scanner, ok := field.Addr().Interface().(sql.Scanner); ok {
		return scanner.Scan(value)
	}

	// Pointer fields: allocate and assign to the element.
	if field.Kind() == reflect.Pointer {
		elem := reflect.New(field.Type().Elem())
		if err := assignValue(elem.Elem(), value); err != nil {
			return err
		}
		field.Set(elem)
		return nil
	}

	rv := reflect.ValueOf(value)
	if rv.Type().AssignableTo(field.Type()) {
		field.Set(rv)
		return nil
	}
	if rv.Type().ConvertibleTo(field.Type()) {
		field.Set(rv.Convert(field.Type()))
		return nil
	}

	// Common driver mismatches
	switch field.Kind() {
	case reflect.Bool:
		switch v := value.(type) {
		case int64:
			field.SetBool(v != 0)
			return nil
		case string:
			field.SetBool(v == "1" || strings.EqualFold(v, "true"))
			return nil
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if v, ok := value.(string); ok {
			// MySQL's text protocol returns numbers as text. A plain
			// decimal parses directly; anything else gets Sscanf's
			// more forgiving reading, as before.
			if n, err := strconv.ParseInt(v, 10, 64); err == nil {
				field.SetInt(n)
				return nil
			}
			var n int64
			if _, err := fmt.Sscanf(v, "%d", &n); err == nil {
				field.SetInt(n)
				return nil
			}
		}
	case reflect.Float32, reflect.Float64:
		if v, ok := value.(string); ok {
			if n, err := strconv.ParseFloat(v, 64); err == nil {
				field.SetFloat(n)
				return nil
			}
			var n float64
			if _, err := fmt.Sscanf(v, "%f", &n); err == nil {
				field.SetFloat(n)
				return nil
			}
		}
	case reflect.String:
		field.SetString(fmt.Sprint(value))
		return nil
	}

	return fmt.Errorf("cannot assign %T to %s", value, field.Type())
}
