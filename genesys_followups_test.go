package genesys

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/genesysflow/go-genesys/console"
	"github.com/genesysflow/go-genesys/console/cli"
	"github.com/genesysflow/go-genesys/container"
	"github.com/genesysflow/go-genesys/contracts"
	genesyserrors "github.com/genesysflow/go-genesys/errors"
	"github.com/genesysflow/go-genesys/http"
	"github.com/genesysflow/go-genesys/log"
	"github.com/genesysflow/go-genesys/mail"
	"github.com/genesysflow/go-genesys/providers"
	"github.com/genesysflow/go-genesys/queue"
	"github.com/genesysflow/go-genesys/view"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// writeConfig writes config/<name>.yaml under root.
func writeConfig(t *testing.T, root, name, content string) {
	t.Helper()
	dir := filepath.Join(root, "config")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, name+".yaml"), []byte(content), 0o600))
}

// captureStdout points os.Stdout - which a console logger writes to - at a
// file for the rest of the test, and returns a function reading it.
func captureStdout(t *testing.T) func() string {
	t.Helper()
	out, err := os.Create(filepath.Join(t.TempDir(), "stdout"))
	require.NoError(t, err)
	stdout := os.Stdout
	os.Stdout = out
	t.Cleanup(func() { os.Stdout = stdout; _ = out.Close() })
	return func() string {
		content, err := os.ReadFile(out.Name())
		require.NoError(t, err)
		return string(content)
	}
}

// The logger the logging config describes is the application's own: the
// one the request log, the error handler and framework warnings write to.
func TestConfigureMakesTheConfiguredLoggerTheApplications(t *testing.T) {
	root := t.TempDir()
	writeConfig(t, root, "logging", "default: console\nlevel: error\n")

	app := Configure(root).Create()

	configured := container.MustResolve[*log.Logger](app)
	assert.Same(t, configured, app.GetLogger(), "app.GetLogger() must be the configured logger")
	assert.Equal(t, contracts.LogLevelError, app.GetLogger().(*log.Logger).Level())
	assert.Same(t, configured, container.MustResolve[contracts.Logger](app))
}

// The error handler reports to the configured logger too: at level
// error, a 404 - reported at info - is not logged.
func TestConfigureReportsErrorsToTheConfiguredLogger(t *testing.T) {
	root := t.TempDir()
	writeConfig(t, root, "logging", "default: console\nlevel: error\n")
	logged := captureStdout(t)

	app := Configure(root).Create()
	require.NoError(t, app.Boot())
	t.Cleanup(func() { _ = app.Terminate() })

	handler := container.MustResolve[*genesyserrors.Handler](app)
	handler.Report(genesyserrors.NotFound())
	assert.Empty(t, logged())
	handler.Report(errors.New("the disk is full"))
	assert.Contains(t, logged(), "the disk is full")
}

// failingProvider fails to register, and records whether its Boot ran on
// what that left behind.
type failingProvider struct{ booted bool }

func (p *failingProvider) Register(contracts.Application) error {
	return errors.New("the widget store is unreachable")
}
func (p *failingProvider) Boot(contracts.Application) error { p.booted = true; return nil }
func (p *failingProvider) Provides() []string               { return nil }

// A provider that fails to register stops the application at boot, as
// one that fails to boot does, rather than being logged and left out.
func TestConfigureStopsTheBootWhenAProviderFailsToRegister(t *testing.T) {
	provider := &failingProvider{}
	app := Configure(t.TempDir()).WithProviders(provider).Create()

	err := app.Boot()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "the widget store is unreachable")
	assert.False(t, provider.booted, "a provider that failed to register must not boot")
}

// A console command that never runs application code - key:generate,
// migrate, the generators - does not print the CSRF warning: the
// application is created for it, but serves nothing. The site warns once,
// on the first request it serves.
func TestConfigureWarnsAboutCSRFOnlyWhenServing(t *testing.T) {
	t.Setenv("APP_KEY", "")
	root := t.TempDir()
	writeConfig(t, root, "logging", "default: console\nlevel: info\n")

	// The console logger writes to the os.Stdout it was built with, so
	// what creating the application logs lands here.
	logged := captureStdout(t)

	app := Configure(root).
		WithMiddleware(func(m *Middleware) { m.ValidateCSRFTokens() }).
		WithRouting(func(routing *Routing) {
			routing.Web(func(r *http.Router) {
				r.Get("/", func(ctx *http.Context) error { return ctx.String("home") })
			})
		}).
		Create()
	require.NoError(t, app.Boot())
	t.Cleanup(func() { _ = app.Terminate() })
	assert.NotContains(t, logged(), "CSRF protection is off", "creating and booting must not warn")

	kernel, err := providers.HTTPKernel(app)
	require.NoError(t, err)
	assert.Equal(t, "home", request(t, kernel, "GET", "/", nil).body)
	assert.Equal(t, "home", request(t, kernel, "GET", "/", nil).body)
	assert.Equal(t, 1, strings.Count(logged(), "CSRF protection is off"), logged())
}

// welcomeMail links to the site from its view.
type welcomeMail struct{}

func (welcomeMail) Envelope() mail.Envelope {
	return mail.Envelope{From: "app@example.com", To: []string{"ada@example.com"}, Subject: "Welcome"}
}
func (welcomeMail) Content() mail.Content { return mail.Content{View: "welcome"} }

// mailWelcome is a queued job that renders and sends welcomeMail.
type mailWelcome struct{}

var (
	welcomeViews  *view.Manager
	welcomeMailer *mail.ArrayMailer
)

func (mailWelcome) JobName() string { return "genesys_test.mailWelcome" }
func (mailWelcome) Handle() error   { return mail.SendWith(welcomeMailer, welcomeViews, welcomeMail{}) }

// A worker renders the mail a job sends with links to the site: the
// route table {{route}} reads is there under queue:work, which never
// serves a request.
func TestQueueWorkRendersRouteLinks(t *testing.T) {
	root := t.TempDir()
	writeConfig(t, root, "queue", "default: memory\n")
	views := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(views, "welcome.html"),
		[]byte(`<a href="{{route "posts.index"}}">Read the posts</a>`), 0o600))

	app := Configure(root).
		WithProviders(&providers.ViewServiceProvider{Config: &view.Config{Path: views}}).
		WithRouting(func(routing *Routing) {
			routing.Web(func(r *http.Router) {
				r.Get("/posts", func(ctx *http.Context) error { return nil }).Name("posts.index")
			})
		}).
		WithJobs(mailWelcome{}).
		Create()
	require.NoError(t, app.Boot())
	t.Cleanup(func() { _ = app.Terminate() })

	welcomeViews = container.MustResolve[*view.Manager](app)
	welcomeMailer = mail.NewArrayMailer()
	jobs, err := container.MustResolve[*queue.Manager](app).Connection()
	require.NoError(t, err)
	require.NoError(t, queue.Dispatch(context.Background(), jobs, mailWelcome{}))

	kernel := container.MustResolve[*console.Kernel](app)
	var stderr bytes.Buffer
	kernel.RootCommand().SetOut(io.Discard)
	kernel.RootCommand().SetErr(&stderr)
	require.NoError(t, kernel.Handle([]string{"queue:work", "--stop-when-empty", "--tries", "1"}), stderr.String())

	sent := welcomeMailer.Sent()
	require.Len(t, sent, 1, "the job must have sent its mail: %s", stderr.String())
	assert.Contains(t, sent[0].GetHTML(), `href="/posts"`)
}

// The application's own commands get the route table too, and a command
// that runs no application code does not run the route files at all.
func TestConsoleCommandsGetTheRoutesTheyMayRender(t *testing.T) {
	var resolved string
	routesRan := 0
	app := Configure(t.TempDir()).
		WithRouting(func(routing *Routing) {
			routing.Web(func(r *http.Router) {
				routesRan++
				r.Get("/posts", func(ctx *http.Context) error { return nil }).Name("posts.index")
			})
		}).
		WithCommands(&cli.Command{Name: "links", Handle: func(c *cli.Context) error {
			router, err := container.Resolve[*http.Router](c.App(), "router")
			if err != nil {
				return err
			}
			resolved, err = router.URLFor("posts.index")
			return err
		}}).
		Create()
	require.NoError(t, app.Boot())
	t.Cleanup(func() { _ = app.Terminate() })

	kernel := container.MustResolve[*console.Kernel](app)
	kernel.RootCommand().SetOut(io.Discard)
	kernel.RootCommand().SetErr(io.Discard)

	require.NoError(t, kernel.Handle([]string{"about"}))
	assert.Equal(t, 0, routesRan, "a command that runs no application code must not run the route files")

	require.NoError(t, kernel.Handle([]string{"links"}))
	assert.Equal(t, "/posts", resolved)
	assert.Equal(t, 1, routesRan)
}

// Every framework command bindRouterForCommands names exists, so a
// renamed one cannot silently lose its routes.
func TestRoutedFrameworkCommandsExist(t *testing.T) {
	app := Configure(t.TempDir()).Create()
	require.NoError(t, app.Boot())
	t.Cleanup(func() { _ = app.Terminate() })
	root := container.MustResolve[*console.Kernel](app).RootCommand()
	for _, name := range routedFrameworkCommands {
		cmd, _, err := root.Find([]string{name})
		require.NoError(t, err, name)
		assert.Equal(t, name, cmd.Name())
	}
}

// A request outside the web group - an API call, the health check -
// neither gets a session cookie nor leaves a session behind.
func TestConfigureSetsNoSessionCookieOnBareRoutes(t *testing.T) {
	app := Configure(t.TempDir()).
		WithRouting(func(routing *Routing) {
			routing.API(func(r *http.Router) {
				r.Get("/ping", func(ctx *http.Context) error { return ctx.String("pong") })
			}).Health("/up")
		}).
		Create()
	require.NoError(t, app.Boot())
	t.Cleanup(func() { _ = app.Terminate() })
	kernel, err := providers.HTTPKernel(app)
	require.NoError(t, err)

	for _, path := range []string{"/api/ping", "/up"} {
		reply := request(t, kernel, "GET", path, nil)
		assert.Equal(t, 200, reply.status, path)
		for _, cookie := range reply.headers["Set-Cookie"] {
			assert.NotContains(t, cookie, "genesys_session", path)
		}
	}
}
