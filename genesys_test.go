package genesys

import (
	"fmt"
	"io"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/genesysflow/go-genesys/config"
	"github.com/genesysflow/go-genesys/console"
	"github.com/genesysflow/go-genesys/console/cli"
	"github.com/genesysflow/go-genesys/container"
	"github.com/genesysflow/go-genesys/contracts"
	"github.com/genesysflow/go-genesys/database/migrations"
	"github.com/genesysflow/go-genesys/database/schema"
	"github.com/genesysflow/go-genesys/events"
	"github.com/genesysflow/go-genesys/foundation"
	"github.com/genesysflow/go-genesys/http"
	httpmw "github.com/genesysflow/go-genesys/http/middleware"
	"github.com/genesysflow/go-genesys/providers"
	"github.com/genesysflow/go-genesys/queue"
	"github.com/genesysflow/go-genesys/schedule"
	"github.com/genesysflow/go-genesys/view"
	"github.com/gofiber/fiber/v3"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// kernelFor builds an HTTP kernel the way `serve` and the example's test
// harness do: from the routes, middleware and server settings Create
// bound in the container.
func kernelFor(t *testing.T, app *foundation.Application) *http.Kernel {
	t.Helper()
	require.NoError(t, app.Boot())
	t.Cleanup(func() { _ = app.Terminate() })

	server := container.MustResolve[*http.KernelConfig](app)
	server.DisableStartupMessage = true
	kernel := http.NewKernel(app, *server)
	kernel.Use(container.MustResolve[[]http.MiddlewareFunc](app)...)
	container.MustResolve[func(*http.Router)](app)(kernel.Router())
	return kernel
}

type reply struct {
	status  int
	body    string
	headers map[string][]string
}

func request(t *testing.T, kernel *http.Kernel, method, path string, form url.Values, headers ...string) reply {
	t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req := httptest.NewRequest(method, path, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	resp, err := kernel.Fiber().Test(req, fiber.TestConfig{Timeout: 0})
	require.NoError(t, err)
	content, _ := io.ReadAll(resp.Body)
	return reply{status: resp.StatusCode, body: string(content), headers: resp.Header}
}

// trail records that a middleware ran, in order, on a response header.
func trail(label string) http.MiddlewareFunc {
	return func(ctx *http.Context, next func() error) error {
		ctx.FiberCtx().Append("X-Trail", label)
		return next()
	}
}

func TestConfigureRoutesWebAndAPIGroups(t *testing.T) {
	app := Configure(t.TempDir()).
		WithRouting(func(routing *Routing) {
			routing.Web(func(r *http.Router) {
				r.Get("/", func(ctx *http.Context) error { return ctx.String("home") }).Name("home")
			}).API(func(r *http.Router) {
				r.Get("/posts/{post}", func(ctx *http.Context) error {
					return ctx.String("post " + ctx.Param("post"))
				}).Name("api.posts.show")
			}).Health("/up").
				Then(func(r *http.Router) {
					r.Get("/bare", func(ctx *http.Context) error { return ctx.String("bare") })
				})
		}).
		WithMiddleware(func(m *Middleware) {
			m.Append(trail("global")).
				Web(trail("web")).
				API(trail("api"))
		}).
		Create()

	kernel := kernelFor(t, app)

	home := request(t, kernel, "GET", "/", nil)
	assert.Equal(t, 200, home.status)
	assert.Equal(t, "home", home.body)
	assert.Equal(t, []string{"global, web"}, home.headers["X-Trail"])

	// API routes are mounted under /api and run the api group, which
	// answers cross-origin requests by default; the web group does not.
	post := request(t, kernel, "GET", "/api/posts/hello", nil, "Origin", "https://elsewhere.test")
	assert.Equal(t, 200, post.status)
	assert.Equal(t, "post hello", post.body)
	assert.Equal(t, []string{"global, api"}, post.headers["X-Trail"])
	assert.NotEmpty(t, post.headers["Access-Control-Allow-Origin"])

	crossOriginHome := request(t, kernel, "GET", "/", nil, "Origin", "https://elsewhere.test")
	assert.Empty(t, crossOriginHome.headers["Access-Control-Allow-Origin"])

	up := request(t, kernel, "GET", "/up", nil)
	assert.Equal(t, 200, up.status)
	assert.JSONEq(t, `{"status":"ok"}`, up.body)

	bare := request(t, kernel, "GET", "/bare", nil)
	assert.Equal(t, "bare", bare.body)
	assert.Equal(t, []string{"global"}, bare.headers["X-Trail"])

	assert.Equal(t, "/api/posts/7", kernel.Router().URL("api.posts.show", map[string]any{"post": 7}))
}

func TestConfigureAPIPrefix(t *testing.T) {
	app := Configure(t.TempDir()).
		WithRouting(func(routing *Routing) {
			routing.API(func(r *http.Router) {
				r.Get("/ping", func(ctx *http.Context) error { return ctx.String("pong") })
			}).APIPrefix("/v2")
		}).
		Create()

	kernel := kernelFor(t, app)
	assert.Equal(t, "pong", request(t, kernel, "GET", "/v2/ping", nil).body)
	assert.Equal(t, 404, request(t, kernel, "GET", "/api/ping", nil).status)
}

func TestConfigureMiddlewareUseReplacesDefaults(t *testing.T) {
	app := Configure(t.TempDir()).
		WithMiddleware(func(m *Middleware) {
			m.Use(trail("only")).Prepend(trail("first"))
		}).
		WithRouting(func(routing *Routing) {
			routing.Web(func(r *http.Router) {
				r.Get("/", func(ctx *http.Context) error { return ctx.String("ok") })
			})
		}).
		Create()

	kernel := kernelFor(t, app)
	got := request(t, kernel, "GET", "/", nil)
	assert.Equal(t, []string{"first, only"}, got.headers["X-Trail"])

	// The default request-ID middleware is gone with the rest.
	assert.Empty(t, got.headers["X-Request-Id"])
}

func TestConfigureMiddlewareUseWithNothingBindsAnEmptyStack(t *testing.T) {
	app := Configure(t.TempDir()).
		WithMiddleware(func(m *Middleware) { m.Use() }).
		Create()

	// Bound, and empty - not missing, which `serve` would read as "use my
	// defaults" and a test harness would fail to resolve.
	stack, err := container.Resolve[[]http.MiddlewareFunc](app)
	require.NoError(t, err)
	assert.NotNil(t, stack)
	assert.Empty(t, stack)
}

func TestConfigureFormsReachPutAndDeleteAndAreCSRFProtected(t *testing.T) {
	t.Setenv("APP_KEY", "base64:dGVzdGluZy1rZXktMzItYnl0ZXMtbG9uZy0xMjM0NTY=")

	app := Configure(t.TempDir()).
		WithMiddleware(func(m *Middleware) {
			m.PreRouting(httpmw.MethodOverride()).
				ValidateCSRFTokens()
		}).
		WithRouting(func(routing *Routing) {
			routing.Web(func(r *http.Router) {
				r.Delete("/posts/{post}", func(ctx *http.Context) error { return ctx.String("deleted") })
			}).API(func(r *http.Router) {
				r.Post("/posts", func(ctx *http.Context) error { return ctx.String("created") })
			})
		}).
		Create()

	kernel := kernelFor(t, app)

	// The form's POST is dispatched as the DELETE it declares - and,
	// carrying no token, refused by the web group's CSRF check.
	forged := request(t, kernel, "POST", "/posts/1", url.Values{"_method": {"DELETE"}})
	assert.Equal(t, 403, forged.status, forged.body)

	// The API group carries no cookie to forge, so it is not checked.
	created := request(t, kernel, "POST", "/api/posts", url.Values{"title": {"x"}})
	assert.Equal(t, 200, created.status, created.body)
	assert.Equal(t, "created", created.body)
}

func TestConfigureWithoutAppKeyLeavesCSRFOff(t *testing.T) {
	t.Setenv("APP_KEY", "")

	app := Configure(t.TempDir()).
		WithMiddleware(func(m *Middleware) { m.ValidateCSRFTokens() }).
		WithRouting(func(routing *Routing) {
			routing.Web(func(r *http.Router) {
				r.Post("/form", func(ctx *http.Context) error { return ctx.String("accepted") })
			})
		}).
		Create()

	kernel := kernelFor(t, app)
	assert.Equal(t, "accepted", request(t, kernel, "POST", "/form", url.Values{}).body)
}

func TestConfigureServerSettings(t *testing.T) {
	app := Configure(t.TempDir()).
		WithServer(func(server *http.KernelConfig) {
			server.BodyLimit = 123
		}).
		Create()

	server := container.MustResolve[*http.KernelConfig](app)
	assert.Equal(t, 123, server.BodyLimit)
	assert.Equal(t, http.DefaultKernelConfig().ReadTimeout, server.ReadTimeout, "unset fields keep the defaults")
}

type appProvider struct {
	providers.BaseProvider
	registered *bool
}

func (p *appProvider) Register(app contracts.Application) error {
	*p.registered = true
	return nil
}

func TestConfigureProviders(t *testing.T) {
	registered := false
	configured := &providers.NotificationServiceProvider{Table: "alerts"}

	builder := Configure(t.TempDir()).
		WithProviders(&appProvider{registered: &registered}, configured)

	list := builder.providerList()

	// A framework provider the application configured takes the
	// default's place rather than registering twice.
	var notifiers []contracts.ServiceProvider
	for _, provider := range list {
		if _, ok := provider.(*providers.NotificationServiceProvider); ok {
			notifiers = append(notifiers, provider)
		}
	}
	require.Len(t, notifiers, 1)
	assert.Same(t, configured, notifiers[0])

	// The application's own come after the framework's, and before the
	// providers that read what the application defines.
	index := func(match func(contracts.ServiceProvider) bool) int {
		for i, provider := range list {
			if match(provider) {
				return i
			}
		}
		return -1
	}
	own := index(func(p contracts.ServiceProvider) bool { _, ok := p.(*appProvider); return ok })
	auth := index(func(p contracts.ServiceProvider) bool { _, ok := p.(*providers.AuthServiceProvider); return ok })
	migrate := index(func(p contracts.ServiceProvider) bool { _, ok := p.(*providers.MigrationServiceProvider); return ok })
	assert.Greater(t, own, auth)
	assert.Less(t, own, migrate)

	builder.Create()
	assert.True(t, registered)
}

type createWidgets struct{}

func (createWidgets) Up(builder *schema.Builder) error   { return nil }
func (createWidgets) Down(builder *schema.Builder) error { return nil }
func (createWidgets) Name() string                       { return "create_widgets" }

func TestConfigureSchedulesMigrationsAndCommands(t *testing.T) {
	ran, raw, booted := false, false, false
	app := Configure(t.TempDir()).
		WithName("widgets", "Widget tracker").
		WithSchedule(func(s *schedule.Schedule) {
			s.Call(func() error { return nil }).Daily().Description("tidy")
		}).
		WithMigrations(createWidgets{}).
		BeforeMigrations(func() error { return nil }).
		WithCommands(&cli.Command{
			Name:        "widgets:count",
			Description: "Count the widgets",
			Handle: func(c *cli.Context) error {
				ran = c.App() != nil
				return nil
			},
		}).
		WithCobra(func(app contracts.Application, root *cobra.Command) {
			root.AddCommand(&cobra.Command{Use: "widgets:raw", RunE: func(*cobra.Command, []string) error {
				raw = app != nil
				return nil
			}})
		}).
		Booted(func(contracts.Application) { booted = true }).
		Create()

	require.NoError(t, app.Boot())
	t.Cleanup(func() { _ = app.Terminate() })
	assert.True(t, booted)

	scheduled := container.MustResolve[*schedule.Schedule](app)
	require.Len(t, scheduled.Events(), 1)

	migrator := container.MustResolve[*migrations.Migrator](app)
	assert.NotNil(t, migrator)

	kernel := container.MustResolve[*console.Kernel](app)
	assert.Equal(t, "widgets", kernel.RootCommand().Use)
	assert.Equal(t, "Widget tracker", kernel.RootCommand().Short)

	kernel.RootCommand().SetArgs([]string{"widgets:count"})
	require.NoError(t, kernel.RootCommand().Execute())
	assert.True(t, ran, "a command-base command runs, with the application")

	kernel.RootCommand().SetArgs([]string{"widgets:raw"})
	require.NoError(t, kernel.RootCommand().Execute())
	assert.True(t, raw, "a Cobra command is added, with the application")
}

func TestConfigureNamesTheCLIAfterItsDirectory(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Inventory")
	app := Configure(root).Create()

	kernel := container.MustResolve[*console.Kernel](app)
	assert.Equal(t, "inventory", kernel.RootCommand().Use)
}

type builderJob struct {
	Note string `json:"note"`
}

func (j *builderJob) Handle() error { return nil }

type builderEvent struct{ Note string }

func TestConfigureJobsAndEvents(t *testing.T) {
	var heard []string
	app := Configure(t.TempDir()).
		WithJobs(&builderJob{}).
		WithEvents(func(dispatcher *events.Dispatcher) {
			events.Listen(dispatcher, func(e *builderEvent) error {
				heard = append(heard, e.Note)
				return nil
			})
		}).
		Create()

	// The listener is checked by type, and the event needs no Name().
	dispatcher := container.MustResolve[*events.Dispatcher](app)
	require.NoError(t, events.Emit(dispatcher, &builderEvent{Note: "hello"}))
	assert.Equal(t, []string{"hello"}, heard)

	// The job is queued under its type's name, which the worker can now
	// resolve - an unregistered name would fail in the worker instead.
	jobs := queue.NewMemoryQueue()
	require.NoError(t, jobs.Push(&builderJob{Note: "queued"}))
	popped, err := jobs.Pop("")
	require.NoError(t, err)
	require.NotNil(t, popped)
	assert.Equal(t, "github.com/genesysflow/go-genesys.builderJob", popped.Name)
	assert.Contains(t, string(popped.Payload), `"note":"queued"`)
}

// A template that links to a route nobody declared stops the application
// when its routes are registered, naming the view and the route, rather
// than rendering an empty href for someone to find later.
func TestConfigureRefusesTemplatesLinkingToUndeclaredRoutes(t *testing.T) {
	views := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(views, "home.html"),
		[]byte(`<a href="{{route "posts.indx"}}">posts</a>`), 0o600))

	build := func(name string) *foundation.Application {
		return Configure(t.TempDir()).
			WithProviders(&providers.ViewServiceProvider{Config: &view.Config{Path: views}}).
			WithRouting(func(routing *Routing) {
				routing.Web(func(router *http.Router) {
					router.Get("/posts", func(ctx *http.Context) error { return nil }).Name(name)
				})
			}).
			Create()
	}

	app := build("posts.index")
	require.NoError(t, app.Boot())
	t.Cleanup(func() { _ = app.Terminate() })
	kernel := http.NewKernel(app, http.KernelConfig{DisableStartupMessage: true})
	routes := container.MustResolve[func(*http.Router)](app)

	defer func() {
		recovered := recover()
		require.NotNil(t, recovered, "registering the routes must fail")
		assert.Contains(t, fmt.Sprint(recovered), `home: route "posts.indx" is not defined`)
	}()
	routes(kernel.Router())
}

func TestConfigureAcceptsTemplatesLinkingToDeclaredRoutes(t *testing.T) {
	views := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(views, "home.html"),
		[]byte(`<a href="{{route "posts.index"}}">posts</a>`), 0o600))

	app := Configure(t.TempDir()).
		WithProviders(&providers.ViewServiceProvider{Config: &view.Config{Path: views}}).
		WithRouting(func(routing *Routing) {
			routing.Web(func(router *http.Router) {
				router.Get("/posts", func(ctx *http.Context) error { return nil }).Name("posts.index")
			})
		}).
		Create()
	assert.NotPanics(t, func() { kernelFor(t, app) })
}

type blogSettings struct {
	Title   string `config:"title,required"`
	PerPage int    `config:"per_page" default:"10"`
}

func TestConfigureBindsTypedConfigSections(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "config"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "config", "blog.yaml"),
		[]byte("title: Field notes\nper_page: \"25\"\n"), 0o600))

	var seen *blogSettings
	app := Configure(root).
		WithConfig(config.Bind[blogSettings]("blog")).
		Booted(func(app contracts.Application) {
			seen = container.MustResolve[*blogSettings](app)
		}).
		Create()
	require.NoError(t, app.Boot())
	t.Cleanup(func() { _ = app.Terminate() })

	require.NotNil(t, seen)
	assert.Equal(t, blogSettings{Title: "Field notes", PerPage: 25}, *seen)
}

func TestConfigureStopsTheBootOnAMisconfiguredSection(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "config"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "config", "blog.yaml"),
		[]byte("per_page: lots\n"), 0o600))

	app := Configure(root).WithConfig(config.Bind[blogSettings]("blog")).Create()
	err := app.Boot()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "blog.title: is required")
	assert.Contains(t, err.Error(), `blog.per_page: "lots" is not a whole number`)
}

// A browser's preflight is an OPTIONS request no route declares. It must
// still reach the api group's CORS policy, not be answered 405 by the
// router before any group middleware runs.
func TestConfigureAnswersAPIPreflights(t *testing.T) {
	app := Configure(t.TempDir()).
		WithRouting(func(routing *Routing) {
			routing.Web(func(r *http.Router) {
				r.Put("/profile", func(ctx *http.Context) error { return ctx.String("saved") })
			}).API(func(r *http.Router) {
				r.Put("/posts/{post}", func(ctx *http.Context) error { return ctx.String("updated") })
			})
		}).
		Create()
	kernel := kernelFor(t, app)

	preflight := request(t, kernel, "OPTIONS", "/api/posts/7", nil,
		"Origin", "https://elsewhere.test", "Access-Control-Request-Method", "PUT")
	assert.Equal(t, 204, preflight.status)
	assert.Equal(t, []string{"*"}, preflight.headers["Access-Control-Allow-Origin"])
	assert.Contains(t, preflight.headers["Access-Control-Allow-Methods"][0], "PUT")

	put := request(t, kernel, "PUT", "/api/posts/7", nil, "Origin", "https://elsewhere.test")
	assert.Equal(t, "updated", put.body)

	// The web group answers no one else's preflight.
	web := request(t, kernel, "OPTIONS", "/profile", nil,
		"Origin", "https://elsewhere.test", "Access-Control-Request-Method", "PUT")
	assert.Empty(t, web.headers["Access-Control-Allow-Origin"])
}

// Without a prefix the API routes share the root with everything else, and
// their preflights must still be answered - path by path, leaving an
// OPTIONS route the application declares to the application.
func TestConfigureAnswersPreflightsWithoutAnAPIPrefix(t *testing.T) {
	app := Configure(t.TempDir()).
		WithRouting(func(routing *Routing) {
			routing.APIPrefix("").API(func(r *http.Router) {
				r.Put("/posts/{post}", func(ctx *http.Context) error { return ctx.String("updated") })
				r.Get("/feed", func(ctx *http.Context) error { return ctx.String("feed") })
				r.Options("/feed", func(ctx *http.Context) error { return ctx.String("feed options") })
			})
		}).
		Create()
	kernel := kernelFor(t, app)

	preflight := request(t, kernel, "OPTIONS", "/posts/7", nil,
		"Origin", "https://elsewhere.test", "Access-Control-Request-Method", "PUT")
	assert.Equal(t, 204, preflight.status)
	assert.Equal(t, []string{"*"}, preflight.headers["Access-Control-Allow-Origin"])

	// An OPTIONS request that is not a preflight reaches the route the
	// application declared for it, past the CORS policy.
	own := request(t, kernel, "OPTIONS", "/feed", nil, "Origin", "https://elsewhere.test")
	assert.Equal(t, "feed options", own.body)
}

// The preflight route an API path gets must not shadow an OPTIONS route
// Then declares for the same path, nor a fallback.
func TestConfigurePreflightsLeaveOtherOptionsRoutesAlone(t *testing.T) {
	app := Configure(t.TempDir()).
		WithRouting(func(routing *Routing) {
			routing.APIPrefix("").API(func(r *http.Router) {
				r.Get("/feed", func(ctx *http.Context) error { return ctx.String("feed") })
				r.Get("/posts", func(ctx *http.Context) error { return ctx.String("posts") })
			}).Then(func(r *http.Router) {
				r.Options("/feed", func(ctx *http.Context) error { return ctx.String("feed options") })
				r.Fallback(func(ctx *http.Context) error { return ctx.String("fallback") })
			})
		}).
		Create()
	kernel := kernelFor(t, app)

	own := request(t, kernel, "OPTIONS", "/feed", nil)
	assert.Equal(t, "feed options", own.body)
	fallback := request(t, kernel, "OPTIONS", "/posts", nil)
	assert.Equal(t, "fallback", fallback.body)

	preflight := request(t, kernel, "OPTIONS", "/posts", nil,
		"Origin", "https://elsewhere.test", "Access-Control-Request-Method", "GET")
	assert.Equal(t, 204, preflight.status)
	assert.Equal(t, []string{"*"}, preflight.headers["Access-Control-Allow-Origin"])
}

// CORS replaces the default policy rather than running after it: an
// origin the new policy refuses must not keep the default's "*".
func TestConfigureReplacesTheAPICORSPolicy(t *testing.T) {
	build := func(shape func(*Middleware)) *http.Kernel {
		app := Configure(t.TempDir()).
			WithRouting(func(routing *Routing) {
				routing.API(func(r *http.Router) {
					r.Get("/posts", func(ctx *http.Context) error { return ctx.String("posts") })
				})
			}).
			WithMiddleware(shape).
			Create()
		return kernelFor(t, app)
	}

	allowlisted := build(func(m *Middleware) {
		m.CORS(httpmw.CORSConfig{
			AllowOrigins: "https://app.example.test",
			AllowMethods: "GET,OPTIONS",
			AllowHeaders: "Origin,Accept",
		})
	})
	allowed := request(t, allowlisted, "GET", "/api/posts", nil, "Origin", "https://app.example.test")
	assert.Equal(t, []string{"https://app.example.test"}, allowed.headers["Access-Control-Allow-Origin"])
	refused := request(t, allowlisted, "GET", "/api/posts", nil, "Origin", "https://evil.test")
	assert.Empty(t, refused.headers["Access-Control-Allow-Origin"])

	without := build(func(m *Middleware) { m.WithoutCORS() })
	plain := request(t, without, "GET", "/api/posts", nil, "Origin", "https://app.example.test")
	assert.Equal(t, "posts", plain.body)
	assert.Empty(t, plain.headers["Access-Control-Allow-Origin"])
	preflight := request(t, without, "OPTIONS", "/api/posts", nil,
		"Origin", "https://app.example.test", "Access-Control-Request-Method", "GET")
	assert.Empty(t, preflight.headers["Access-Control-Allow-Origin"])
}
