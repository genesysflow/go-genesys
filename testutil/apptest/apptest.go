// Package apptest boots a Go-Genesys application for its tests, exactly as
// `serve` runs it - every provider, the real routes, the real middleware -
// against a private in-memory database, with mail and queued jobs kept in
// memory where a test can read them:
//
//	func TestHomePage(t *testing.T) {
//	    app := apptest.Boot(t, bootstrap.App)
//
//	    app.Browser().Get("/").AssertOK().AssertSee("Welcome")
//	}
//
// The HTTP kernel is built by providers.HTTPKernel, the function `serve`
// and `route:list` use, so a test cannot pass on wiring the application
// does not have: the "router", the route facade and *http.Kernel are
// bound, template route names are checked, and a route file that fails
// fails Boot.
package apptest

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/genesysflow/go-genesys/container"
	"github.com/genesysflow/go-genesys/database"
	"github.com/genesysflow/go-genesys/database/migrations"
	facademail "github.com/genesysflow/go-genesys/facades/mail"
	"github.com/genesysflow/go-genesys/foundation"
	"github.com/genesysflow/go-genesys/hash"
	"github.com/genesysflow/go-genesys/http"
	"github.com/genesysflow/go-genesys/http/middleware"
	"github.com/genesysflow/go-genesys/mail"
	"github.com/genesysflow/go-genesys/notifications"
	"github.com/genesysflow/go-genesys/providers"
	"github.com/genesysflow/go-genesys/queue"
	"golang.org/x/crypto/bcrypt"
)

// App is a booted application and the pieces a test asserts on.
type App struct {
	// App is the application, booted.
	App *foundation.Application

	// Kernel is the HTTP kernel, built as `serve` builds it.
	Kernel *http.Kernel

	// Mail is where every mail goes: the default mailer, the mail facade
	// and the notification mailer all point here.
	Mail *mail.ArrayMailer

	// Queue is the default queue connection. Jobs wait here until a test
	// drains them - queue.NewWorker(app.Queue).Drain() - which is what makes
	// "the request queued the work" assertable.
	Queue *queue.MemoryQueue

	t testing.TB
}

// Option adjusts how Boot prepares the application.
type Option func(*options)

type options struct {
	env            [][2]string
	skipMigrations bool
}

// overrides reports whether WithEnv set any of the keys.
func (o options) overrides(keys ...string) bool {
	for _, kv := range o.env {
		for _, key := range keys {
			if kv[0] == key {
				return true
			}
		}
	}
	return false
}

// WithEnv sets an environment variable for the test, before the
// application is created - so it wins over .env and over Boot's own
// defaults:
//
//	apptest.Boot(t, bootstrap.App, apptest.WithEnv("APP_ENV", "production"))
func WithEnv(key, value string) Option {
	return func(o *options) { o.env = append(o.env, [2]string{key, value}) }
}

// WithoutMigrations leaves the database empty, for a test that sets up its
// own schema or never touches one.
func WithoutMigrations() Option {
	return func(o *options) { o.skipMigrations = true }
}

// testingKey is the APP_KEY a test runs with unless WithEnv gives another:
// sessions, CSRF tokens and encryption need one, and a test must not
// depend on a developer's .env holding it.
const testingKey = "base64:dGVzdGluZy1rZXktMzItYnl0ZXMtbG9uZy0xMjM0NTY="

// databases numbers the in-memory databases, so no two tests - nor two
// runs of one test under -count - ever share one.
var databases atomic.Uint64

// lowerHashCost drops the bcrypt work factor once per test binary. Every
// factory user, login and registration hashes a password, and at the
// production cost each takes seconds under the race detector; what a test
// checks does not depend on the work factor. It is never raised back: the
// cost is a process-wide setting, and resetting it under a parallel test
// would race with that test's hashing.
var lowerHashCost sync.Once

// Boot creates the application with create, boots it, runs its migrations
// against a private in-memory SQLite database, and builds its HTTP kernel
// exactly as `serve` does. Everything it sets up is torn down when the
// test ends.
//
// create is the application's bootstrap.App. It is given the application
// root: the nearest directory above the working directory holding a
// go.mod, since a package's tests run in their own directory.
//
// The application runs with APP_ENV=testing, LOG_LEVEL=error (so the
// request log stays out of the test output), in-memory sessions, a fixed
// APP_KEY, and DB_CONNECTION=sqlite with DB_DATABASE naming the private
// database; WithEnv overrides any of them. The config must read those
// variables - the scaffolded config does - and Boot fails the test when
// the database the application ended up with is not the private one.
//
// Boot uses t.Setenv, so a test calling it cannot be parallel.
func Boot(t testing.TB, create func(basePath ...string) *foundation.Application, opts ...Option) *App {
	t.Helper()

	o := options{}
	for _, opt := range opts {
		opt(&o)
	}

	root, err := findRoot()
	if err != nil {
		t.Fatalf("apptest: %v", err)
	}

	dsn := fmt.Sprintf("file:apptest_%d_%s?mode=memory&cache=shared", databases.Add(1), sanitize(t.Name()))
	defaults := [][2]string{
		{"APP_ENV", "testing"},
		{"LOG_LEVEL", "error"},
		{"SESSION_DRIVER", "memory"},
		{"APP_KEY", testingKey},
		{"DB_CONNECTION", "sqlite"},
		{"DB_DATABASE", dsn},
	}
	// Set before create runs: .env never overrides a variable already set,
	// and the logger the request log writes to is built while creating.
	for _, kv := range append(defaults, o.env...) {
		t.Setenv(kv[0], kv[1])
	}

	lowerHashCost.Do(func() { hash.SetDefaultCost(bcrypt.MinCost) })

	app := create(root)
	if err := app.Boot(); err != nil {
		t.Fatalf("apptest: the application failed to boot: %v", err)
	}

	manager, _ := container.Resolve[*database.Manager](app)
	t.Cleanup(func() {
		if manager != nil {
			_ = manager.Close()
		}
		database.SetDefault(nil)
	})
	if manager != nil && !o.overrides("DB_CONNECTION", "DB_DATABASE") {
		checkPrivateDatabase(t, manager, dsn)
	}

	if !o.skipMigrations {
		if migrator, err := container.Resolve[*migrations.Migrator](app); err == nil && migrator != nil {
			if _, err := migrator.Run(); err != nil {
				t.Fatalf("apptest: migrations failed: %v", err)
			}
		}
	}

	a := &App{App: app, t: t}
	a.Mail = installArrayMailer(app)
	a.Queue = installMemoryQueue(app)

	if cfg, err := container.Resolve[*http.KernelConfig](app); err == nil && cfg != nil {
		cfg.DisableStartupMessage = true
	}
	kernel, err := providers.HTTPKernel(app)
	if err != nil {
		t.Fatalf("apptest: the routes failed to register: %v", err)
	}
	a.Kernel = kernel

	return a
}

// HTTP returns a fresh API-style client: it asks for JSON, and has a
// cookie jar of its own.
func (a *App) HTTP() *http.TestCase {
	return http.NewTestCase(a.t, a.Kernel).WithHeader("Accept", "application/json")
}

// browserAccept is what a browser asks for when it navigates. The
// framework reads it to choose between an HTML redirect and a JSON error
// body, so a test of the site has to send it too.
const browserAccept = "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8"

// Browser returns a fresh client that behaves like a browser on the site:
// it asks for HTML, keeps its cookies, and submits a form with the CSRF
// token the last page set and that page as its Referer - fetch the page
// holding the form first, as a reader would.
func (a *App) Browser() *http.TestCase {
	csrf := middleware.DefaultCSRFConfig()
	return http.NewTestCase(a.t, a.Kernel).
		WithHeader("Accept", browserAccept).
		WithCSRF(csrf.CookieName, csrf.FieldName)
}

// installArrayMailer points every way the application sends mail at one
// in-memory mailer.
func installArrayMailer(app *foundation.Application) *mail.ArrayMailer {
	cfg := app.GetConfig()
	mailer := mail.NewArrayMailer(mail.Config{
		FromAddress: cfg.GetString("mail.from_address"),
		FromName:    cfg.GetString("mail.from_name"),
	})
	mail.SetDefaultMailer(mailer)
	facademail.SetInstance(mailer)
	if notifier, err := container.Resolve[*notifications.Manager](app); err == nil && notifier != nil {
		notifier.SetMailer(mailer)
	}
	return mailer
}

// installMemoryQueue makes an in-memory queue the default connection.
func installMemoryQueue(app *foundation.Application) *queue.MemoryQueue {
	jobs := queue.NewMemoryQueue()
	if manager, err := container.Resolve[*queue.Manager](app); err == nil && manager != nil {
		manager.Register("testing", jobs)
		manager.SetDefaultConnection("testing")
	}
	return jobs
}

// checkPrivateDatabase fails the test when the application's default
// connection is not the in-memory database Boot named - a config that
// ignores DB_CONNECTION or DB_DATABASE would otherwise run the tests
// against the developer's database.
func checkPrivateDatabase(t testing.TB, manager *database.Manager, dsn string) {
	t.Helper()

	cfg, ok := manager.GetConfig()
	if !ok {
		return
	}
	if cfg.Driver != "sqlite" && cfg.Driver != "sqlite3" || cfg.Database != dsn {
		t.Fatalf("apptest: the default database connection is %s %q, not the private in-memory database; "+
			"config/database.yaml must read its default from ${DB_CONNECTION} and the sqlite database from ${DB_DATABASE}",
			cfg.Driver, cfg.Database)
	}
}

// findRoot returns the nearest directory, from the working directory up,
// that holds a go.mod.
func findRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("no go.mod above the working directory, so there is no application root")
		}
		dir = parent
	}
}

// sanitize keeps a test name usable inside a DSN.
func sanitize(name string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			return r
		default:
			return '_'
		}
	}, name)
}
