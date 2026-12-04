package database

import (
	"context"
	"errors"
	"fmt"
	"reflect"

	"github.com/genesysflow/go-genesys/query"
)

// KeyOf returns a model's primary key - model being a struct the ORM
// reads, or a pointer to one - and whether it has a non-zero one.
func KeyOf(model any) (any, bool) {
	value := reflect.ValueOf(model)
	for value.Kind() == reflect.Pointer {
		if value.IsNil() {
			return nil, false
		}
		value = value.Elem()
	}
	meta, err := metaFor(value.Type())
	if err != nil || meta.pkIndex < 0 {
		return nil, false
	}
	key := value.FieldByIndex(meta.fields[meta.pkIndex].index)
	if key.IsZero() {
		return nil, false
	}
	return key.Interface(), true
}

// KeyTypeOf returns the Go type of a model's primary key, for decoding a
// key stored elsewhere - a queued job's - back into it.
func KeyTypeOf(t reflect.Type) (reflect.Type, bool) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	meta, err := metaFor(t)
	if err != nil || meta.pkIndex < 0 {
		return nil, false
	}
	return t.FieldByIndex(meta.fields[meta.pkIndex].index).Type, true
}

// FindByType loads the model of struct type t with the given primary key,
// for code that knows the model's type only at run time - the queue,
// reloading a job's models. It returns a *t, or ErrNotFound. A
// soft-deleted model is not found.
func FindByType(ctx context.Context, t reflect.Type, id any) (any, error) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	meta, err := metaFor(t)
	if err != nil {
		return nil, err
	}
	if meta.pkIndex < 0 {
		return nil, fmt.Errorf("database: %s has no primary key to find it by", t)
	}

	name := ""
	if namer, ok := reflect.New(t).Interface().(ConnectionNamer); ok {
		name = namer.ConnectionName()
	}
	manager := Default()
	if manager == nil {
		return nil, errors.New("database: no default manager - register the DatabaseServiceProvider or call database.SetDefault")
	}
	conn := manager.Connection(name)
	var executor query.Executor = conn
	if ctx != nil {
		if tx := transactionIn(ctx, conn.Name()); tx != nil {
			executor = tx
		}
		executor = query.WithContext(ctx, executor)
	}

	builder := query.New(conn.Driver(), executor).Table(meta.table).
		Where(meta.fields[meta.pkIndex].column, id).Limit(1)
	found, err := fetchInto(conn.Driver(), executor, t, builder)
	if err != nil {
		return nil, err
	}
	if found.Len() == 0 {
		return nil, ErrNotFound
	}
	model := reflect.New(t)
	model.Elem().Set(found.Index(0))
	return model.Interface(), nil
}
