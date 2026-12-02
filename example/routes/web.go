package routes

import (
	"path/filepath"
	"time"

	"github.com/genesysflow/go-genesys/auth"
	"github.com/genesysflow/go-genesys/database"
	"github.com/genesysflow/go-genesys/example/app/http/blog"
	"github.com/genesysflow/go-genesys/example/app/models"
	"github.com/genesysflow/go-genesys/example/app/policies"
	"github.com/genesysflow/go-genesys/example/app/settings"
	"github.com/genesysflow/go-genesys/facades/storage"
	"github.com/genesysflow/go-genesys/http"
)

// Web registers the browser-facing routes. They run the web middleware
// group, which bootstrap/app.go gives CSRF protection; sessions are on,
// and the signed-in user resolved, for every request.
func Web(r *http.Router) {
	app := r.App()
	s := resolveServices(app)

	// Stylesheets and scripts, so {{asset "css/app.css"}} resolves to a
	// file rather than a 404. The root is taken from the application's
	// base path rather than the working directory, because the test suite
	// runs from example/tests and would otherwise look for public/ inside
	// it.
	r.Static("/assets", filepath.Join(app.BasePath(), "public"))

	r.Get("/", home(s.settings)).Name("home")
	r.Get("/welcome", welcome).Name("welcome")
	r.Get("/health", health).Name("health")
	r.Get("/filesystem/test", filesystemTest)

	// Login, registration, logout and password resets: the controller
	// `make:auth` scaffolds, wired to this application's user model.
	authController(s).Routes(r)

	posts := &blog.Controller{Queue: s.queue, Events: s.events}
	tokens := &blog.API{Tokens: s.tokens}

	// Public reading.
	r.Get("/posts", posts.Index).Name("posts.index")
	r.Get("/posts/{post}", posts.Show).Name("posts.show")

	// Writing needs a session. Each route that acts on a post is guarded
	// by the policy method that governs it - a misspelt ability does not
	// compile - so the handler never runs for a caller who may not. Posts
	// are addressed by slug throughout, so the guard binds on the same
	// column the handlers do.
	can := func(ability func(*policies.PostPolicy, auth.Authenticatable, *models.Post) bool) http.MiddlewareFunc {
		return auth.Authorize(ability, "post", models.Posts.Slug)
	}

	r.Middleware(auth.Authenticated(auth.Options{RedirectTo: "/login"})).Group(func(r *http.Router) {
		// Where an unpublished post is found again: the author's own,
		// and every author's for an editor.
		r.Get("/drafts", posts.Drafts).Name("posts.drafts")
		r.Get("/drafts/new", posts.Create).Name("posts.create")
		r.Post("/posts", posts.Store)
		r.Post("/posts/{post}/comments", posts.Comment).Name("posts.comment")

		r.Get("/posts/{post}/edit", posts.Edit, can((*policies.PostPolicy).Update)).Name("posts.edit")
		r.Put("/posts/{post}", posts.Update, can((*policies.PostPolicy).Update))
		r.Delete("/posts/{post}", posts.Destroy, can((*policies.PostPolicy).Delete))

		// Publishing is an editor's call.
		r.Post("/posts/{post}/publish", posts.Publish, can((*policies.PostPolicy).Publish)).Name("posts.publish")

		// API tokens are issued from the session-authenticated site, on
		// a page that also lists what the caller already holds - and a
		// token outlives the reason it was minted, so there has to be a
		// way to take one back.
		r.Get("/api-tokens", tokens.ShowTokens).Name("tokens.index")
		r.Post("/api-tokens", tokens.IssueToken).Name("tokens.store")
		r.Delete("/api-tokens/{token}", tokens.RevokeToken).Name("tokens.destroy")
	})
}

// home is the landing page: what the blog holds, and links into it.
func home(app *settings.App) http.HandlerFunc {
	return func(ctx *http.Context) error {
		// Nothing here is worth a 500. A landing page that cannot reach the
		// database should still render, empty, so the reader can at least
		// find the navigation.
		posts, err := models.Posts.Query().
			WhereNotNull(models.Posts.PublishedAt).
			With(models.Posts.Author).
			Latest(models.Posts.PublishedAt).
			Limit(3).
			Get()
		if err != nil {
			posts = []models.Post{}
		}

		return ctx.View("home", map[string]any{
			"posts": posts,
			"counts": map[string]any{
				"posts":    countOf[models.Post](),
				"users":    countOf[models.User](),
				"comments": countOf[models.Comment](),
			},
			"env": app.Env,
		})
	}
}

// welcome is a server-rendered view with no database behind it.
func welcome(ctx *http.Context) error {
	return ctx.View("welcome", map[string]any{
		"title": "Go-Genesys",
		"now":   time.Now().Format(time.RFC1123),
	})
}

// health answers uptime checks. The framework's own is at /up; this one
// predates it and is kept for the monitors already pointed at it.
func health(ctx *http.Context) error {
	return ctx.JSONResponse(map[string]any{"status": "healthy"})
}

// filesystemTest round-trips a file through the default disk.
func filesystemTest(ctx *http.Context) error {
	c := ctx.FiberCtx().Context()
	if err := storage.Put(c, "test.txt", "Hello Filesystem!"); err != nil {
		return err
	}
	content, err := storage.Get(c, "test.txt")
	if err != nil {
		return err
	}
	return ctx.JSONResponse(map[string]any{
		"content": content,
		"exists":  storage.Exists(c, "test.txt"),
		"path":    storage.Url("test.txt"),
	})
}

// countOf totals a table for the landing page's summary, reporting zero
// when the count cannot be taken: a missing number is a cosmetic loss,
// and not worth refusing to render the page over.
func countOf[T any]() int64 {
	total, err := database.Query[T]().Count()
	if err != nil {
		return 0
	}
	return total
}
