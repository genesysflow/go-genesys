package http

import (
	goerrors "errors"
	"fmt"
	"strconv"

	"github.com/genesysflow/go-genesys/database"
	"github.com/genesysflow/go-genesys/errors"
)

// BindModel resolves a route parameter into a model, Laravel
// route-model-binding style. A missing record becomes a 404 error:
//
//	router.GET("/users/:user", func(ctx *http.Context) error {
//	    user, err := http.BindModel[models.User](ctx, "user")
//	    if err != nil {
//	        return err
//	    }
//	    return ctx.Resource(user)
//	})
//
// The query runs under the request's context, so a Timeout deadline stops
// it and a traced request records it. A route that declares no such
// parameter is reported as the wiring mistake it is, rather than
// answering every request 404.
func BindModel[T any](ctx *Context, param string) (*T, error) {
	raw, err := routeParam(ctx, param)
	if err != nil {
		return nil, err
	}

	var id any = raw
	if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
		id = n
	}

	return notFound(database.Find[T](id, database.Context(ctx.Context())))
}

// BindModelBy resolves a route parameter against a custom column
// (e.g. a slug) instead of the primary key.
func BindModelBy[T any](ctx *Context, param, column string) (*T, error) {
	raw, err := routeParam(ctx, param)
	if err != nil {
		return nil, err
	}
	return notFound(database.FirstWhere[T](column, raw, database.Context(ctx.Context())))
}

// routeParam reads the parameter a model is bound from. An empty one is
// a 404 - an optional parameter left out - unless the route never
// declared it.
func routeParam(ctx *Context, param string) (string, error) {
	raw := ctx.Param(param)
	if raw != "" {
		return raw, nil
	}
	if route := ctx.Route(); route != nil && !route.HasParam(param) {
		return "", fmt.Errorf("http: %s %s has no {%s} parameter to bind a model from",
			route.GetMethod(), route.GetPath(), param)
	}
	return "", errors.NotFound()
}

// notFound turns the ORM's ErrNotFound into a 404.
func notFound[T any](model *T, err error) (*T, error) {
	if goerrors.Is(err, database.ErrNotFound) {
		return nil, errors.NotFound()
	}
	return model, err
}
