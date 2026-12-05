package database

import (
	"fmt"
	"reflect"
	"sort"
	"strings"
)

// Table is a model's table, typed by the model: the base of the
// descriptors `genesys models` generates, so a query reads
//
//	models.Posts.Query().
//	    Where(models.Posts.Slug, slug).
//	    With(models.Posts.Author).
//	    First()
//
// with every column and relation name a field the compiler checks, rather
// than a string a typo turns into a failed query - or, for a relation,
// into a panic on the first request that loads it.
type Table[T any] struct {
	name string
}

// TableFor describes T's table, checking the model as it does: an unknown
// relation kind, a relation on the wrong kind of field, an unknown column
// cast, or a relation key that is not a column of the model it belongs
// on - rel:"belongsTo,fk:ownr_id" - panics here, when the package holding
// the descriptor is initialised, as the program starts, rather than on
// the first query that happens to load it. Pivot and intermediate tables
// are not models, so their names and columns (pivot, pfk, prk, through,
// fk of a through relation) can only be checked by the database.
func TableFor[T any]() Table[T] {
	typ := reflect.TypeFor[T]()
	if err := checkModel(typ); err != nil {
		panic(err)
	}

	meta, err := metaFor(typ)
	if err != nil {
		panic(err)
	}
	return Table[T]{name: meta.table}
}

// checkModel checks a model's columns and relations, and that every model
// a relation points at is itself well formed.
func checkModel(typ reflect.Type) (err error) {
	// Column casts are checked as panics deep inside the metadata walk;
	// report them like the rest.
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("%v", recovered)
		}
	}()

	if _, err := metaFor(typ); err != nil {
		return err
	}
	relations, err := relationsFor(typ)
	if err != nil {
		return err
	}
	names := make([]string, 0, len(relations))
	for name := range relations {
		names = append(names, name)
	}
	sort.Strings(names) // report the same problem first on every run
	for _, name := range names {
		rel := relations[name]
		if rel.related != nil && rel.related != typ {
			if _, err := metaFor(rel.related); err != nil {
				return fmt.Errorf("database: %s.%s: %w", typ.Name(), rel.name, err)
			}
			if _, err := relationsFor(rel.related); err != nil {
				return fmt.Errorf("database: %s.%s: %w", typ.Name(), rel.name, err)
			}
		}
		if err := checkRelationKeys(typ, rel); err != nil {
			return err
		}
	}
	return nil
}

// checkRelationKeys checks that each key a relation joins on is a column
// of the model it must be on - the columns eager loading reads from the
// models' fields. Keys on a pivot or intermediate table are not checked:
// those tables are not models.
func checkRelationKeys(parent reflect.Type, rel *relation) error {
	parentMeta, err := metaFor(parent)
	if err != nil {
		return err
	}
	var relatedMeta *modelMeta
	if rel.related != nil && rel.kind != relMorphTo {
		if relatedMeta, err = metaFor(rel.related); err != nil {
			return err
		}
	}

	type need struct {
		meta   *modelMeta
		model  reflect.Type
		column string
		what   string
		option string
	}
	var needs []need
	onParent := func(column, what, option string) {
		needs = append(needs, need{parentMeta, parent, column, what, option})
	}
	onRelated := func(column, what, option string) {
		needs = append(needs, need{relatedMeta, rel.related, column, what, option})
	}

	switch rel.kind {
	case relHasOne, relHasMany:
		onParent(rel.ownerKey, "owner key", "ok")
		onRelated(rel.foreignKey, "foreign key", "fk")
	case relMorphOne, relMorphMany:
		// Only the id is read from the related model's fields; the type
		// column is matched in SQL and need not be a field.
		onParent(rel.ownerKey, "owner key", "ok")
		onRelated(rel.morphIDCol(), "morph id column", "as")
	case relBelongsTo:
		onParent(rel.foreignKey, "foreign key", "fk")
		onRelated(rel.ownerKey, "owner key", "ok")
	case relBelongsToMany, relMorphToMany:
		onParent(rel.ownerKey, "owner key", "ok")
		onRelated(rel.ownerKey, "owner key", "ok")
	case relMorphTo:
		onParent(rel.morphIDCol(), "morph id column", "as")
		onParent(rel.morphTypeCol(), "morph type column", "as")
	case relHasOneThrough, relHasManyThrough:
		onParent(rel.ownerKey, "owner key", "ok")
		onRelated(rel.secondKey, "second key", "sk")
	}

	for _, n := range needs {
		if n.meta == nil {
			continue
		}
		if _, ok := n.meta.byCol[n.column]; !ok {
			if field, read := untaggedNearMiss(n.meta, n.model, n.column); field != "" {
				return fmt.Errorf("database: %s.%s: the %s %q is not a column of %s: the field %s.%s, which has no db tag, is read as %q; tag it db:%q",
					parent.Name(), rel.name, n.what, n.column, n.meta.table, n.model.Name(), field, read, n.column)
			}
			return fmt.Errorf("database: %s.%s: the %s %q is not a column of %s (no field of %s is tagged db:%q); fix the relation's %s option or add the field",
				parent.Name(), rel.name, n.what, n.column, n.meta.table, n.model.Name(), n.column, n.option)
		}
	}
	return nil
}

// TableName is the table's name, for the few places that take a table
// rather than a model - a unique-rule's table, a raw query builder.
func (t Table[T]) TableName() string {
	return t.name
}

// Query starts a query for the model - database.Query[T].
func (t Table[T]) Query(scope ...*TxScope) *ModelQuery[T] {
	return Query[T](scope...)
}

// Find loads the model with the primary key id - database.Find[T].
func (t Table[T]) Find(id any, scope ...*TxScope) (*T, error) {
	return Find[T](id, scope...)
}

// untaggedNearMiss finds the field meant to hold column but read as
// another one: an untagged OwnerID is inferred as "owner_i_d", not the
// "owner_id" a relation joins on. It returns the field's name and the
// column it is read as, or "" when no field is a near miss.
func untaggedNearMiss(meta *modelMeta, model reflect.Type, column string) (field, read string) {
	squash := func(s string) string { return strings.ToLower(strings.ReplaceAll(s, "_", "")) }
	for col, f := range meta.byCol {
		if col == column || squash(col) != squash(column) {
			continue
		}
		sf := model.FieldByIndex(f.index)
		if _, tagged := sf.Tag.Lookup("db"); tagged {
			continue
		}
		return sf.Name, col
	}
	return "", ""
}
