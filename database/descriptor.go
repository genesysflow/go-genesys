package database

import (
	"fmt"
	"reflect"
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
// relation kind, a relation on the wrong kind of field or an unknown
// column cast panics here - when the package holding the descriptor is
// initialised, as the program starts - rather than on the first query
// that happens to load it.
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
	for _, rel := range relations {
		if rel.related == nil || rel.related == typ {
			continue
		}
		if _, err := metaFor(rel.related); err != nil {
			return fmt.Errorf("database: %s.%s: %w", typ.Name(), rel.name, err)
		}
		if _, err := relationsFor(rel.related); err != nil {
			return fmt.Errorf("database: %s.%s: %w", typ.Name(), rel.name, err)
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
