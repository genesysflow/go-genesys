package apptest_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/genesysflow/go-genesys"
	"github.com/genesysflow/go-genesys/auth"
	"github.com/genesysflow/go-genesys/container"
	"github.com/genesysflow/go-genesys/contracts"
	"github.com/genesysflow/go-genesys/database"
	"github.com/genesysflow/go-genesys/database/schema"
	facaderoute "github.com/genesysflow/go-genesys/facades/route"
	"github.com/genesysflow/go-genesys/foundation"
	"github.com/genesysflow/go-genesys/http"
	"github.com/genesysflow/go-genesys/mail"
	"github.com/genesysflow/go-genesys/testutil/apptest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type User struct {
	database.Model
	Email    string `db:"email"`
	Password string `db:"password"`
}

func (u *User) GetAuthIdentifier() any  { return u.ID }
func (u *User) GetAuthPassword() string { return u.Password }

type createUsers struct{}

func (createUsers) Name() string { return "2026_01_01_000000_create_users_table" }
func (createUsers) Up(builder *schema.Builder) error {
	return builder.Create("users", func(table *schema.Blueprint) {
		table.ID()
		table.String("email", 255)
		table.String("password", 255)
		table.Timestamps()
	})
}
func (createUsers) Down(builder *schema.Builder) error { return builder.Drop("users") }

// scaffold writes the config a `genesys new` application has, and a view
// that links to a named route.
func scaffold(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"config/database.yaml":             "default: ${DB_CONNECTION:-sqlite}\nconnections:\n  sqlite:\n    driver: sqlite\n    database: ${DB_DATABASE:-storage/database.sqlite}\n    foreign_key_constraints: true\n",
		"config/logging.yaml":              "default: ${LOG_CHANNEL:-console}\nlevel: ${LOG_LEVEL:-info}\n",
		"config/session.yaml":              "driver: ${SESSION_DRIVER:-file}\ncookie: genesys_session\n",
		"config/view.yaml":                 "path: resources/views\n",
		"resources/views/posts/index.html": `<a href="{{route "posts.show" (dict "slug" "hello")}}">hello</a>`,
	}
	for name, content := range files {
		path := filepath.Join(root, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	}
	return root
}

// app is a small application built the way bootstrap/app.go builds one.
func app(t *testing.T, routes func(*http.Router)) func(...string) *foundation.Application {
	root := scaffold(t)
	return func(...string) *foundation.Application {
		return genesys.Configure(root).
			WithAuth(auth.NewORMUserProvider[User]()).
			WithMigrations(createUsers{}).
			WithRouting(func(routing *genesys.Routing) { routing.Web(routes) }).
			Create()
	}
}

func webRoutes(r *http.Router) {
	r.GET("/posts", func(ctx *http.Context) error { return ctx.View("posts.index", nil) }).Name("posts.index")
	r.GET("/posts/:slug", func(ctx *http.Context) error { return ctx.String(ctx.Param("slug")) }).Name("posts.show")
	r.Middleware(auth.Authenticated()).Group(func(r *http.Router) {
		r.GET("/dashboard", func(ctx *http.Context) error {
			return ctx.String(fmt.Sprint("dashboard of ", auth.UserFrom(ctx).GetAuthIdentifier()))
		})
	})
}

// Boot builds the kernel the way `serve` does, so everything a template, a
// route file and a handler reach for is there: the router behind {{route}},
// the route facade, and *http.Kernel in the container.
func TestBootBuildsTheKernelServeBuilds(t *testing.T) {
	a := apptest.Boot(t, app(t, webRoutes))

	a.Browser().Get("/posts").AssertOK().AssertSee(`href="/posts/hello"`)

	link, err := facaderoute.URLFor("posts.show", map[string]any{"slug": "x"})
	require.NoError(t, err)
	assert.Equal(t, "/posts/x", link)

	assert.Same(t, a.Kernel, container.MustResolve[*http.Kernel](a.App))
}

// The migrations ran against a private database, and ActingAs gets past
// the auth middleware.
func TestBootMigratesAndActingAsAuthenticates(t *testing.T) {
	a := apptest.Boot(t, app(t, webRoutes))

	user := &User{Email: "ada@example.com", Password: "x"}
	require.NoError(t, database.Create(user))

	a.HTTP().Get("/dashboard").AssertUnauthorized()
	a.HTTP().ActingAs(user).Get("/dashboard").AssertOK().AssertSee(fmt.Sprint("dashboard of ", user.ID))
	a.Browser().ActingAs(user).Get("/dashboard").AssertOK()
}

// Mail goes to the array mailer, jobs to the memory queue, and the request
// log stays out of the test output.
func TestBootCapturesMailAndQuietsTheLog(t *testing.T) {
	a := apptest.Boot(t, app(t, webRoutes))

	assert.Same(t, mail.Mailer(a.Mail), mail.DefaultMailer())
	require.NotNil(t, a.Queue)
	assert.Equal(t, contracts.LogLevelError, a.App.GetLogger().Level(),
		"the logger the request log writes to is at error")
	assert.Equal(t, "testing", a.App.Environment())
}

// WithEnv overrides Boot's defaults; WithoutMigrations leaves the schema
// alone.
func TestBootOptions(t *testing.T) {
	a := apptest.Boot(t, app(t, webRoutes), apptest.WithEnv("APP_ENV", "staging"), apptest.WithoutMigrations())

	assert.Equal(t, "staging", a.App.Environment())
	_, err := database.Query[User]().Count()
	assert.Error(t, err, "no migrations ran, so there is no users table")
}

// fatalT records the first Fatalf and stops the call there, so a test can
// check that Boot fails.
type fatalT struct {
	testing.TB
	message string
}

type fatal struct{}

func (f *fatalT) Fatalf(format string, args ...any) {
	f.message = fmt.Sprintf(format, args...)
	panic(fatal{})
}

func bootFails(t *testing.T, create func(...string) *foundation.Application, opts ...apptest.Option) string {
	t.Helper()
	recorder := &fatalT{TB: t}
	func() {
		defer func() {
			if r := recover(); r != nil {
				if _, ok := r.(fatal); !ok {
					panic(r)
				}
			}
		}()
		apptest.Boot(recorder, create, opts...)
	}()
	require.NotEmpty(t, recorder.message, "Boot should have failed")
	return recorder.message
}

// A route file that fails fails Boot, as it stops `serve`.
func TestBootFailsWhenTheRoutesFail(t *testing.T) {
	message := bootFails(t, app(t, func(r *http.Router) {
		r.GET("/", func(ctx *http.Context) error { return nil })
		panic(`middleware alias "auht" is not defined`)
	}))
	assert.Contains(t, message, `middleware alias "auht" is not defined`)
}

// A config that ignores DB_DATABASE would point the tests at the
// developer's database; Boot refuses to run them there.
func TestBootRefusesADatabaseItDidNotChoose(t *testing.T) {
	root := scaffold(t)
	require.NoError(t, os.WriteFile(filepath.Join(root, "config/database.yaml"),
		[]byte("default: sqlite\nconnections:\n  sqlite:\n    driver: sqlite\n    database: "+filepath.Join(root, "dev.sqlite")+"\n"), 0o644))

	message := bootFails(t, func(...string) *foundation.Application {
		return genesys.Configure(root).Create()
	})
	assert.Contains(t, message, "not the private in-memory database")
}
