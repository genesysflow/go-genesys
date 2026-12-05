package http_test

import (
	"strings"
	"testing"

	generrors "github.com/genesysflow/go-genesys/errors"
	"github.com/genesysflow/go-genesys/foundation"
	genhttp "github.com/genesysflow/go-genesys/http"
	"github.com/genesysflow/go-genesys/http/middleware"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A failed AssertSee shows the page's content, not the first 200 bytes of
// its <head>.
func TestAssertSeeShowsThePageContent(t *testing.T) {
	k := testKernel(t)
	head := "<head><style>" + strings.Repeat("body{margin:0}", 30) + "</style></head>"
	k.GET("/short", func(ctx *genhttp.Context) error {
		return ctx.HTML("<!DOCTYPE html><html>" + head + "<body><main><h1>Your drafts</h1></main></body></html>")
	})
	k.GET("/long", func(ctx *genhttp.Context) error {
		long := strings.Repeat(head, 20)
		return ctx.HTML("<!DOCTYPE html><html>" + long + "<body><nav>menu</nav><MAIN class=\"page\"><h1>Your drafts</h1></MAIN></body></html>")
	})

	recorder := &recordingT{}
	tc := genhttp.NewTestCase(recorder, k)

	tc.Get("/short").AssertSee("Published posts")
	require.Len(t, recorder.failures, 1)
	assert.Contains(t, recorder.failures[0], "<h1>Your drafts</h1>")

	tc.Get("/long").AssertSee("Published posts")
	require.Len(t, recorder.failures, 2)
	assert.Contains(t, recorder.failures[1], "<h1>Your drafts</h1>")
	assert.NotContains(t, recorder.failures[1], "<style>", "a long page is narrowed to its <main>")
	assert.NotContains(t, recorder.failures[1], "menu")

	tc.Get("/short").AssertStatus(201)
	require.Len(t, recorder.failures, 3)
	assert.Contains(t, recorder.failures[2], "<h1>Your drafts</h1>")
}

// WithCSRF submits a form the way a browser does: the token from the page
// fetched before it, and that page as the Referer. WithoutCSRF leaves the
// token out, to check that a form without one is refused.
func TestWithCSRFSubmitsFormsLikeABrowser(t *testing.T) {
	k := testKernel(t)
	csrf := middleware.DefaultCSRFConfig()
	csrf.Secret = []byte("0123456789abcdef0123456789abcdef")
	csrf.CookieInsecure = true

	var referer string
	k.Router().Middleware(middleware.CSRF(csrf)).Group(func(r *genhttp.Router) {
		r.GET("/posts/new", func(ctx *genhttp.Context) error { return ctx.HTML("<form></form>") })
		r.POST("/posts", func(ctx *genhttp.Context) error {
			referer = ctx.FiberCtx().Get("Referer")
			return ctx.String("saved " + ctx.FiberCtx().FormValue("title"))
		})
	})

	tc := genhttp.NewTestCase(t, k).WithCSRF(csrf.CookieName, csrf.FieldName)
	tc.Get("/posts/new").AssertOK()
	tc.PostForm("/posts", map[string]string{"title": "Hello"}).AssertOK().AssertSee("saved Hello")
	assert.Equal(t, "http://example.com/posts/new", referer)

	tc.WithoutCSRF().PostForm("/posts", map[string]string{"title": "Forged"}).AssertForbidden()
}

// Without the framework error handler, the kernel's own JSON error carries
// "message" alongside "error", the key the validation shape uses.
func TestKernelFallbackErrorCarriesMessage(t *testing.T) {
	app := foundation.New()
	require.NoError(t, app.Boot())
	k := genhttp.NewKernel(app, genhttp.KernelConfig{DisableStartupMessage: true})
	k.GET("/missing", func(ctx *genhttp.Context) error { return generrors.NotFound("No such post") })

	genhttp.NewTestCase(t, k).WithHeader("Accept", "application/json").
		Get("/missing").AssertNotFound().
		AssertJson(map[string]any{"error": "No such post", "message": "No such post", "status": 404, "success": false})
}
