package tests

import (
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/genesysflow/go-genesys/auth"
	"github.com/genesysflow/go-genesys/container"
	"github.com/genesysflow/go-genesys/database"
	"github.com/genesysflow/go-genesys/example/app/models"
	"github.com/genesysflow/go-genesys/example/bootstrap"
	"github.com/genesysflow/go-genesys/example/database/factories"
	"github.com/genesysflow/go-genesys/foundation"
	genhttp "github.com/genesysflow/go-genesys/http"
	"github.com/genesysflow/go-genesys/mail"
	"github.com/genesysflow/go-genesys/queue"
	"github.com/genesysflow/go-genesys/testutil/apptest"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

// harness is a booted copy of the real application, wired to a private
// in-memory database, with the pieces a test needs to assert on.
type harness struct {
	app    *foundation.Application
	kernel *genhttp.Kernel
	tc     *genhttp.TestCase
	mailer *mail.ArrayMailer
	jobs   *queue.MemoryQueue
	tokens *auth.TokenRepository

	// page is where the browser is: the Referer a form submission
	// carries, and what "back" means after a validation failure.
	page string
}

// boot builds the application exactly as `serve` does - every provider,
// the real routes, the real middleware - against a throwaway database,
// through testutil/apptest. A wiring regression fails here, not in
// production.
func boot(t *testing.T, opts ...apptest.Option) *harness {
	t.Helper()

	// The example's root, not the framework's: the example shares the
	// framework's go.mod, so the nearest one is a directory too far up.
	// Config, views and storage are addressed relative to the example.
	root := appRoot(t)
	app := apptest.Boot(t, func(...string) *foundation.Application {
		return bootstrap.App(root)
	}, opts...)

	return &harness{
		app:    app.App,
		kernel: app.Kernel,
		tc:     app.Browser(),
		mailer: app.Mail,
		jobs:   app.Queue,
		tokens: container.MustResolve[*auth.TokenRepository](app.App),
	}
}

// bootProduction boots the application as it runs on a production box,
// which is where the difference between "debug on" and "debug off"
// stops being cosmetic.
func bootProduction(t *testing.T) *harness {
	t.Helper()

	return boot(t,
		apptest.WithEnv("APP_ENV", "production"),
		apptest.WithEnv("APP_DEBUG", "false"),
		// A deployment does not carry the developer's .env, so the config
		// defaults are what actually apply there - which is the point of
		// checking them.
		apptest.WithEnv("SESSION_SECURE", ""),
	)
}

// appRoot returns the example application's directory, which is the
// parent of this test package.
func appRoot(t *testing.T) string {
	t.Helper()

	root, err := filepath.Abs("..")
	require.NoError(t, err)
	return root
}

// author creates a signed-in-able author.
func (h *harness) author(t *testing.T) *models.User {
	t.Helper()
	user, err := factories.Users.CreateOne()
	require.NoError(t, err)
	return user
}

// editor creates a user who may act on anyone's post.
func (h *harness) editor(t *testing.T) *models.User {
	t.Helper()
	user, err := factories.Editors.CreateOne()
	require.NoError(t, err)
	return user
}

// post creates a draft by an author.
func (h *harness) post(t *testing.T, author *models.User) *models.Post {
	t.Helper()
	post, err := factories.Posts.CreateOne(func(p *models.Post) { p.AuthorID = author.ID })
	require.NoError(t, err)
	return post
}

// published creates a live post by an author.
func (h *harness) published(t *testing.T, author *models.User) *models.Post {
	t.Helper()
	post, err := factories.Published.CreateOne(func(p *models.Post) { p.AuthorID = author.ID })
	require.NoError(t, err)
	return post
}

// signIn drives the real login form, so a test's user arrives with the
// session a browser would have.
func (h *harness) signIn(t *testing.T, user *models.User) *models.User {
	t.Helper()

	h.submit(t, "/login", "/login", map[string]string{
		"email":    user.Email,
		"password": factories.Password,
	}).AssertRedirect()

	return user
}

// testOrigin is the origin fiber's test transport gives a request, and
// so the origin a browser driving these tests would report - where a
// "back" redirect after a failed form points.
const testOrigin = "http://example.com"

// age backdates a row's updated_at, so a test can reach a state that
// would otherwise take months to arrive at.
func (h *harness) age(t *testing.T, table string, id int64, interval string) {
	t.Helper()

	manager := container.MustResolve[*database.Manager](h.app)
	connection := manager.Connection()
	require.NotNil(t, connection)

	_, err := connection.Exec(
		"UPDATE "+table+" SET updated_at = datetime('now', ?) WHERE id = ?",
		interval, id,
	)
	require.NoError(t, err)
}

// queued reports how many jobs are waiting.
func (h *harness) queued(t *testing.T) int64 {
	t.Helper()

	size, err := h.jobs.Size("")
	require.NoError(t, err)
	return size
}

// work drains the queue, which is what a worker process does - here it
// happens inline, so a test can assert on what the job left behind.
func (h *harness) work(t *testing.T) error {
	t.Helper()

	return queue.NewWorker(h.jobs).Drain()
}

// plantIntended stores a post-login destination in the session, the way
// only this application can - the auth middleware records the path a
// guest asked for, never a value from the query string. It exists so a
// test can check what happens if one gets in anyway.
func (h *harness) plantIntended(t *testing.T, target string) {
	t.Helper()

	h.kernel.GET("/_test/plant-intended", func(ctx *genhttp.Context) error {
		ctx.SetIntendedURL(ctx.Query("to"))
		return ctx.String("planted")
	})

	h.tc.Get("/_test/plant-intended?to=" + url.QueryEscape(target)).AssertOK()
}

// resetToken reads the token the reset mail carried, the way a reader
// would by following the link.
func (h *harness) resetToken(t *testing.T) string {
	t.Helper()

	sent := h.mailer.Sent()
	require.NotEmpty(t, sent, "no reset mail was sent")

	body := sent[len(sent)-1].GetHTML()
	_, after, found := strings.Cut(body, "token=")
	require.True(t, found, "the reset mail carries no token: %s", body)

	raw, _, _ := strings.Cut(after, "&")
	token, err := url.QueryUnescape(raw)
	require.NoError(t, err)
	return token
}

// token mints a personal access token for a user, the way the site's
// token page does.
func (h *harness) token(t *testing.T, user *models.User, abilities ...string) string {
	t.Helper()

	plaintext, _, err := h.tokens.Create(user, "test", abilities, nil)
	require.NoError(t, err)
	return plaintext
}

// api drives the JSON API: a bearer token instead of a session, and a
// client that asks for JSON rather than HTML.
func (h *harness) api(t *testing.T, token string) *genhttp.TestCase {
	t.Helper()

	return genhttp.NewTestCase(t, h.kernel).
		WithHeader("Accept", "application/json").
		WithToken(token)
}

// visit fetches a page and remembers it as where the browser is, so a
// form posted next carries the Referer a real submission would.
func (h *harness) visit(t *testing.T, path string) *genhttp.TestResponse {
	t.Helper()

	h.page = path
	return h.tc.Get(path)
}

// onAPage makes sure the browser has fetched a page, which is what mints
// the CSRF token a form carries.
func (h *harness) onAPage(t *testing.T) {
	t.Helper()

	if h.page == "" {
		h.visit(t, "/posts").AssertOK()
	}
}

// form posts a form from wherever the browser currently is. The browser
// client adds the CSRF token and the Referer, as a rendered form would.
func (h *harness) form(t *testing.T, action string, fields map[string]string) *genhttp.TestResponse {
	t.Helper()

	h.onAPage(t)
	return h.tc.Do(genhttp.Post(action).WithForm(fields))
}

// formRequest builds a form submission with a method other than POST -
// the PUT and DELETE a REST route wants, sent as the verb itself. This is
// the script's way in; a browser cannot send it, and reaches the same
// route through browserForm below.
func (h *harness) formRequest(t *testing.T, method, action string, fields map[string]string) *genhttp.TestRequest {
	t.Helper()

	h.onAPage(t)
	if fields == nil {
		fields = map[string]string{}
	}
	return genhttp.NewTestRequest(method, action).WithForm(fields)
}

// browserForm posts a form the way a browser actually does: as a POST,
// with the verb declared in the _method field that method_field renders.
//
// It exists because formRequest sends the real verb, which no browser
// can - so a route reachable only through a form was, for a long time,
// covered by tests that never took the path a reader takes.
func (h *harness) browserForm(t *testing.T, method, action string, fields map[string]string) *genhttp.TestResponse {
	t.Helper()

	values := make(map[string]string, len(fields)+1)
	for key, value := range fields {
		values[key] = value
	}
	values["_method"] = method
	return h.form(t, action, values)
}

// editForm opens a post's edit page and saves it, which is the gesture
// the uniqueness-ignoring rule has to survive.
func (h *harness) editForm(t *testing.T, post *models.Post, fields map[string]string) *genhttp.TestResponse {
	t.Helper()

	h.visit(t, "/posts/"+post.Slug+"/edit").AssertOK()
	return h.tc.Do(h.formRequest(t, "PUT", "/posts/"+post.Slug, fields))
}

// submit is the whole browser gesture: open the page carrying the form,
// then post it. A validation failure comes back to that page, which is
// what makes "back with errors and old input" assertable.
func (h *harness) submit(t *testing.T, page, action string, fields map[string]string) *genhttp.TestResponse {
	t.Helper()

	h.visit(t, page).AssertOK()
	return h.form(t, action, fields)
}
