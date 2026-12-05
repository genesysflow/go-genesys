package bootstrap

import (
	"time"

	"github.com/genesysflow/go-genesys"
	"github.com/genesysflow/go-genesys/auth"
	"github.com/genesysflow/go-genesys/config"
	"github.com/genesysflow/go-genesys/database/seed"
	"github.com/genesysflow/go-genesys/events"
	appconsole "github.com/genesysflow/go-genesys/example/app/console"
	"github.com/genesysflow/go-genesys/example/app/jobs"
	"github.com/genesysflow/go-genesys/example/app/listeners"
	"github.com/genesysflow/go-genesys/example/app/models"
	"github.com/genesysflow/go-genesys/example/app/policies"
	"github.com/genesysflow/go-genesys/example/app/providers"
	"github.com/genesysflow/go-genesys/example/app/settings"
	"github.com/genesysflow/go-genesys/example/app/tasks"
	m "github.com/genesysflow/go-genesys/example/database/migrations"
	"github.com/genesysflow/go-genesys/example/database/seeders"
	"github.com/genesysflow/go-genesys/example/routes"
	"github.com/genesysflow/go-genesys/foundation"
	"github.com/genesysflow/go-genesys/http"
	"github.com/genesysflow/go-genesys/http/middleware"
	"github.com/genesysflow/go-genesys/schedule"
)

// App creates the application.
//
// The base path defaults to the working directory, which is where the
// binary runs from. Tests pass the application root explicitly, since a
// package's tests run in their own directory.
func App(basePath ...string) *foundation.Application {
	return genesys.Configure(basePath...).
		WithName("example", "Go-Genesys Example Application",
			"A demonstration application showcasing the Go-Genesys framework features.").
		WithProviders(
			&providers.AppServiceProvider{},
			// The blog's own wiring: the editors' override and the
			// polymorphic registry.
			&providers.BlogServiceProvider{},
		).
		WithAuth(auth.NewORMUserProvider[models.User]()).
		// Who may do what to a post, bound to the model by its type. A
		// policy whose abilities do not fit the model stops the boot.
		WithPolicies(auth.PolicyFor[models.Post](&policies.PostPolicy{})).
		// config/app.yaml, read into a struct at boot: a missing APP_URL
		// stops the application rather than mailing links to "/reset".
		WithConfig(config.Bind[settings.App]("app")).
		WithRouting(func(routing *genesys.Routing) {
			routing.Web(routes.Web).
				API(routes.API).
				Health("/up").
				Then(routes.Devtools)
		}).
		WithMiddleware(func(m *genesys.Middleware) {
			// The headers that cost nothing and close whole classes of
			// attack: no MIME sniffing, no framing, no referrer leaking to
			// other sites. HSTS is deliberately left off until the
			// operator knows every subdomain is served over TLS.
			m.Append(middleware.Secure())

			// Who is reading, and what they may do, on every request - not
			// only the guarded ones. A public page has to know both: to
			// show an edit link, and to let a draft's author past the
			// policy that hides it. Both find the guard and the gate
			// themselves, once the providers have built them.
			m.Append(auth.ResolveUsers(), auth.ShareGate())

			// The blog's edit, delete and revoke buttons are HTML forms,
			// and a form can only be submitted as GET or POST. This turns
			// the _method field that method_field renders into the verb
			// the router dispatches on.
			//
			// It runs before routing because it has to: ordinary
			// middleware runs inside the handler the router already
			// picked, and a POST that meant DELETE has been answered 405
			// long before it gets a turn. It also settles the verb before
			// the CSRF check and the request log look at it.
			m.PreRouting(middleware.MethodOverride())

			// Forms are protected. The token API is not in the web group,
			// and needs no exemption: it authenticates with a bearer
			// token rather than a cookie, and without a cookie there is
			// no cross-site request to forge.
			m.ValidateCSRFTokens()
		}).
		WithServer(func(server *http.KernelConfig) {
			server.AppName = "Example App"
			server.ServerHeader = "Example"
			server.BodyLimit = 100 * 1024 * 1024 // 100MB, for large uploads
			server.ReadTimeout = 60 * time.Second
			server.WriteTimeout = 60 * time.Second
		}).
		// Scheduled tasks: run with `example schedule:work` (or
		// schedule:run from system cron).
		WithSchedule(func(s *schedule.Schedule) {
			s.Call(func() error { return nil }).Hourly().Description("example heartbeat")

			// Housekeeping: only in production, only at night, and only on
			// one instance when several run this schedule.
			s.Call(tasks.PruneStaleDrafts).
				DailyAt("03:00").
				Timezone("UTC").
				Environments("production").
				OnOneServer().
				Description("prune stale drafts")

			// A digest, dispatched to a worker rather than run inline.
			s.Call(tasks.QueueWeeklyDigest).
				WeeklyOn(1, "08:00").
				Description("queue the weekly digest")
		}).
		// Database seeders: run with `example db:seed`.
		WithSeeders(func(r *seed.Runner) {
			r.AddFunc("users", seeders.SeedUsers)
			r.AddFunc("blog", seeders.SeedBlog)
		}).
		BeforeMigrations(m.BeforeAllMigrations).
		WithMigrations(
			&m.CreateUsersTable{},
			&m.CreateBlogTables{},
			&m.AddRoleToUsers{},
			&m.AddRememberTokenToUsers{},
			// DO NOT DELETE: Add new migrations here
		).
		// Queued work, so a worker can turn a payload back into its job.
		WithJobs(&jobs.PublishPost{}, &jobs.WeeklyDigest{}).
		// When a post goes live, queue the follow-up work rather than
		// doing it in the request that published it. The listener's
		// event type is checked by the compiler, not matched by name.
		WithEvents(func(dispatcher *events.Dispatcher) {
			events.Listen(dispatcher, listeners.QueuePublishing)
		}).
		WithCommands(appconsole.BlogStatsCommand()).
		Create()
}
