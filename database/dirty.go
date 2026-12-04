package database

import (
	"reflect"
	"time"
)

// SyncOriginal snapshots the model's current column values as its
// pristine state. The ORM calls this after fetching, creating, and
// updating; call it manually only when bypassing the ORM.
func SyncOriginal[T any](model *T) {
	meta, err := metaFor(reflect.TypeOf(model).Elem())
	if err != nil {
		return
	}
	if holder, ok := any(model).(originalHolder); ok {
		holder.setOriginal(meta.values(reflect.ValueOf(model).Elem(), false))
	}
}

// GetOriginal returns the column values as last synced with the
// database, or nil for a model that was never fetched or saved.
func GetOriginal[T any](model *T) map[string]any {
	if holder, ok := any(model).(originalHolder); ok {
		return holder.getOriginal()
	}
	return nil
}

// GetDirty returns the columns whose current value differs from the last
// synced state, mapped to their new values. A model with no synced state
// reports every column as dirty.
func GetDirty[T any](model *T) map[string]any {
	meta, err := metaFor(reflect.TypeOf(model).Elem())
	if err != nil {
		return nil
	}
	// The copy is compared field by field only when it is of the model's
	// own type. Asked through another type - &user.Model, or a Model
	// copied into a different struct - the comparison goes by column
	// name, through the map GetOriginal builds from the copy.
	if holder, ok := any(model).(originalHolder); ok {
		if pristine := holder.getPristine(); pristine != nil &&
			reflect.TypeOf(pristine).Elem() == reflect.TypeOf(model).Elem() {
			return meta.dirtyAgainst(reflect.ValueOf(pristine).Elem(), reflect.ValueOf(model).Elem())
		}
	}

	current := meta.values(reflect.ValueOf(model).Elem(), false)

	original := GetOriginal(model)
	if original == nil {
		return current
	}

	dirty := make(map[string]any)
	for column, value := range current {
		if !columnValuesEqual(original[column], value) {
			dirty[column] = value
		}
	}
	return dirty
}

// IsDirty reports whether any column (or one of the given columns)
// changed since the model was last synced with the database.
func IsDirty[T any](model *T, columns ...string) bool {
	dirty := GetDirty(model)
	if len(columns) == 0 {
		return len(dirty) > 0
	}
	for _, column := range columns {
		if _, ok := dirty[column]; ok {
			return true
		}
	}
	return false
}

// columnValuesEqual compares two column values, treating time.Time by
// instant (a wall-clock reading with and without monotonic time still
// compares equal).
func columnValuesEqual(a, b any) bool {
	if at, ok := a.(time.Time); ok {
		if bt, ok := b.(time.Time); ok {
			return at.Equal(bt)
		}
	}
	if ap, ok := a.(*time.Time); ok {
		if bp, ok := b.(*time.Time); ok {
			if ap == nil || bp == nil {
				return ap == bp
			}
			return ap.Equal(*bp)
		}
	}
	return reflect.DeepEqual(a, b)
}

// dirtyAgainst is GetDirty for a model holding a pristine copy: it
// compares the copy and the model field by field, with no snapshot map
// to build, and agrees with columnValuesEqual on every field. Only models
// without JSON casts hold a copy, so each column's value is its field's.
func (m *modelMeta) dirtyAgainst(pristine, current reflect.Value) map[string]any {
	dirty := make(map[string]any)
	for i := range m.fields {
		f := &m.fields[i]
		before, after := pristine.FieldByIndex(f.index), current.FieldByIndex(f.index)
		if !fieldValuesEqual(before, after) {
			dirty[f.column] = after.Interface()
		}
	}
	return dirty
}

// fieldValuesEqual is columnValuesEqual for two fields of the same type,
// comparing the common kinds in place rather than boxing them first.
func fieldValuesEqual(a, b reflect.Value) bool {
	if a.Type() == timeType {
		return a.Addr().Interface().(*time.Time).Equal(*b.Addr().Interface().(*time.Time))
	}
	switch a.Kind() {
	case reflect.String:
		return a.String() == b.String()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return a.Int() == b.Int()
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return a.Uint() == b.Uint()
	case reflect.Bool:
		return a.Bool() == b.Bool()
	case reflect.Float32, reflect.Float64:
		return a.Float() == b.Float()
	}
	return columnValuesEqual(a.Interface(), b.Interface())
}
