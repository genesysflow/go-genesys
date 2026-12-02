package routes

import (
	"context"
	"strconv"

	"github.com/genesysflow/go-genesys/auth"
	"github.com/genesysflow/go-genesys/example/app/http/blog"
	"github.com/genesysflow/go-genesys/example/app/models"
	exampledb "github.com/genesysflow/go-genesys/example/database/db"
	"github.com/genesysflow/go-genesys/facades/db"
	"github.com/genesysflow/go-genesys/http"
	"github.com/genesysflow/go-genesys/validation"
)

// API registers the JSON API. It is mounted under /api and runs the api
// middleware group, which answers cross-origin requests; it carries no
// session, so it needs no CSRF protection either.
func API(r *http.Router) {
	// v1: users through SQLC-generated queries.
	r.Prefix("/v1").Name("api.").Group(func(r *http.Router) {
		r.Get("/users", listUsers).Name("users.index")
		r.Post("/users", createUser).Name("users.store")
		r.Get("/users/{id}", getUser).Name("users.show")
		r.Delete("/users/{id}", deleteUser).Name("users.destroy")

		r.Post("/validate", validateExample).Name("validate")
	})

	// v2: the same users through the ORM, with form requests,
	// pagination, route-model binding and caching.
	r.Prefix("/v2").Name("api.v2.").Group(func(r *http.Router) {
		r.Get("/users", listUsersORM).Name("users.index")
		r.Post("/users", createUserORM).Name("users.store")
		r.Get("/users/{user}", showUserORM).Name("users.show")
		r.Delete("/users/{user}", deleteUserORM).Name("users.destroy")
		r.Get("/stats", statsORM).Name("stats")
	})

	// The blog, authenticated with the personal access tokens issued at
	// /api-tokens rather than a session. Each write also needs the token
	// to carry the ability for it.
	s := resolveServices(r.App())
	posts := &blog.API{Tokens: s.tokens}
	tokenGuard := auth.NewPersonalAccessTokenGuard("api", s.tokens, auth.NewORMUserProvider[models.User]())

	r.Prefix("/blog").
		Name("api.").
		Middleware(auth.Middleware(tokenGuard)).
		Group(func(r *http.Router) {
			r.Get("/posts", posts.Index).Name("posts.index")
			r.Get("/posts/{post}", posts.Show).Name("posts.show")
			r.Post("/posts", posts.Store, auth.RequireAbility("posts:write")).Name("posts.store")
			r.Get("/me", posts.Me, auth.RequireAbility("profile:read")).Name("me")
		})
}

// listUsers handles GET /api/v1/users
func listUsers(ctx *http.Context) error {
	queries := exampledb.New(db.DB())
	users, err := queries.ListUsers(context.Background())
	if err != nil {
		return ctx.Status(500).JSONResponse(map[string]any{
			"success": false,
			"message": "Failed to fetch users",
			"error":   err.Error(),
		})
	}
	return ctx.JSONResponse(map[string]any{
		"success": true,
		"data":    users,
	})
}

// createUser handles POST /api/v1/users
func createUser(ctx *http.Context) error {
	type CreateUserRequest struct {
		Name      string `json:"name" validate:"required,min=2,max=100"`
		Email     string `json:"email" validate:"required,email"`
		Birthdate string `json:"birthdate"`
	}

	var req CreateUserRequest
	if err := ctx.Bind(&req); err != nil {
		return ctx.BadRequest("Invalid JSON body")
	}

	validator := validation.New()
	result := validator.Validate(&req)
	if result.Fails() {
		return ctx.Status(422).JSONResponse(map[string]any{
			"success": false,
			"message": "Validation failed",
			"errors":  result.Messages(),
		})
	}

	queries := exampledb.New(db.DB())
	user, err := queries.CreateUser(context.Background(), exampledb.CreateUserParams{
		Name:      req.Name,
		Email:     req.Email,
		Birthdate: req.Birthdate,
	})
	if err != nil {
		return ctx.Status(500).JSONResponse(map[string]any{
			"success": false,
			"message": "Failed to create user",
			"error":   err.Error(),
		})
	}

	return ctx.Status(201).JSONResponse(map[string]any{
		"success": true,
		"message": "User created successfully",
		"data":    user,
	})
}

// getUser handles GET /api/v1/users/:id
func getUser(ctx *http.Context) error {
	idStr := ctx.Param("id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		return ctx.BadRequest("Invalid user ID")
	}

	queries := exampledb.New(db.DB())
	user, err := queries.GetUser(context.Background(), id)
	if err != nil {
		return ctx.Status(404).JSONResponse(map[string]any{
			"success": false,
			"message": "User not found",
		})
	}

	return ctx.JSONResponse(map[string]any{
		"success": true,
		"data":    user,
	})
}

// deleteUser handles DELETE /api/v1/users/:id
func deleteUser(ctx *http.Context) error {
	idStr := ctx.Param("id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		return ctx.BadRequest("Invalid user ID")
	}

	queries := exampledb.New(db.DB())
	if err := queries.DeleteUser(context.Background(), id); err != nil {
		return ctx.Status(500).JSONResponse(map[string]any{
			"success": false,
			"message": "Failed to delete user",
			"error":   err.Error(),
		})
	}

	return ctx.JSONResponse(map[string]any{
		"success": true,
		"message": "User deleted successfully",
	})
}

// validateExample handles POST /api/v1/validate
func validateExample(ctx *http.Context) error {
	type CreateUserRequest struct {
		Name      string `json:"name" validate:"required,min=2,max=100"`
		Email     string `json:"email" validate:"required,email"`
		Birthdate string `json:"birthdate" validate:"required"`
	}

	var req CreateUserRequest
	if err := ctx.Bind(&req); err != nil {
		return ctx.BadRequest("Invalid JSON body")
	}

	validator := validation.New()
	result := validator.Validate(&req)
	if result.Fails() {
		return ctx.Status(422).JSONResponse(map[string]any{
			"success": false,
			"message": "Validation failed",
			"errors":  result.Messages(),
		})
	}

	return ctx.JSONResponse(map[string]any{
		"success": true,
		"message": "Validation passed",
		"data":    req,
	})
}
