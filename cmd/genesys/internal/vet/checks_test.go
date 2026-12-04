package vet

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/genesysflow/go-genesys/config"
	"github.com/genesysflow/go-genesys/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// shop is an application spread over packages - models, handlers,
// routes, settings, commands, events, templates and config - with one
// mistake per marked line, and the correct form of each beside it, which
// must not be reported. Its handlers and models live in other packages
// than the routes and queries that name them, as an application's do.
//
// A line holding "MISTAKE <check>" must be reported exactly once, under
// that check; no other line may be. ´ stands for a backquote.
var shop = map[string]string{
	"config/app.yaml":  "name: Shop\nurl: http://localhost\n",
	"config/shop.yaml": "per_page: 10\nretention_days: 30\nprobe_timeout: 5s\nmail:\n  from: a@b.c\n",
	"config/view.yaml": "path: resources/views\nlayout: layouts.ap # MISTAKE view\n",

	"resources/views/layouts/app.html":      `{{.content}}`,
	"resources/views/components/badge.html": `<span>{{.label}}</span>`,
	"resources/views/projects/form.html":    `<form></form>`,
	"resources/views/projects/show.html": `<h1>{{config "app.name"}}</h1>
<p>{{config "app.nme"}}</p> {{/* MISTAKE config */}}
{{template "projects.form" .}}
{{template "projects.frm" .}} {{/* MISTAKE view */}}
{{component "badge" (dict "label" "ok")}}
{{if .x}}{{component "badg"}}{{end}} {{/* MISTAKE view */}}
<a href="{{route "projects.show" (dict "project" 1)}}">show</a>
<a href="{{route "projects.shw"}}">show</a> {{/* MISTAKE route */}}
{{config "app.secret"}} {{/* genesys:vet-ignore */}}
`,

	"app/models/models.go": `package models

import "github.com/genesysflow/go-genesys/database"

type User struct {
	database.Model
	Name     string     ´db:"name"´
	Projects []*Project ´rel:"hasMany,fk:owner_id"´
	Tasks    []*Task    ´rel:"hasMany"´ // MISTAKE relation
}

type Project struct {
	database.Model
	Slug    string  ´db:"slug"´
	OwnerID int64   ´db:"owner_id"´
	Owner   *User   ´rel:"belongsTo"´
	Creator *User   ´rel:"belongsTo,fk:owner_idd"´ // MISTAKE relation
	Tasks   []*Task ´rel:"hasMany"´
	Tags    []*Tag  ´rel:"belongsToMany,pivot:project_tag"´
	Labels  []*Tag  ´rel:"belongsToMany,pivot:project_tagz"´ // MISTAKE relation
}

func (Project) TableName() string { return "projects" }

type Task struct {
	database.Model
	ProjectID int64  ´db:"project_id"´
	Done      bool   ´db:"done"´
	Project   *Project ´rel:"belongsTo"´
}

type Tag struct {
	database.Model
	Name string ´db:"name"´
}

type Check struct {
	database.Model
	OK bool ´db:"ok"´
}

type Comment struct {
	database.Model
	CommentableType string ´db:"commentable_type"´
	CommentableID   int64  ´db:"commentable_id"´
	Commentable     any    ´rel:"morphTo,as:commentable"´
	Subject         any    ´rel:"morphTo,as:subject"´ // MISTAKE relation
}

var Checks = struct{ database.Table[Check] }{database.TableFor[Check]()}
`,

	"database/migrations/create.go": `package migrations

import "github.com/genesysflow/go-genesys/database/schema"

func Up(builder *schema.Builder) error {
	return builder.Create("project_tag", func(table *schema.Blueprint) {
		table.BigInteger("project_id")
	})
}
`,

	"app/policies/policies.go": `package policies

import (
	"example.test/shop/app/models"
	"github.com/genesysflow/go-genesys/auth"
)

type ProjectPolicy struct{}

func (ProjectPolicy) Update(user auth.Authenticatable, project *models.Project) bool { return true }
func (ProjectPolicy) ViewAny(user auth.Authenticatable) bool { return true }
func (ProjectPolicy) owner(user auth.Authenticatable) bool { return true }
`,

	"app/http/requests/requests.go": `package requests

import (
	"github.com/genesysflow/go-genesys/http"
	"github.com/genesysflow/go-genesys/validation"
	"github.com/genesysflow/go-genesys/validation/rule"
	"github.com/go-playground/validator/v10"
)

type UpdateProject struct {
	Name    string ´json:"name" validate:"required,max=80"´
	Slug    string ´json:"slug" validate:"requird"´ // MISTAKE rule
	Code    string ´json:"code" validate:"omitempty,slug|alphanum"´
	Due     string ´json:"due" validate:"omitempty,date_format=2006-01-02"´
	Hidden  string ´json:"-" validate:"-"´
	Current string ´json:"-"´
}

func (r *UpdateProject) PrepareForValidation(ctx *http.Context) error {
	r.Current = ctx.Param("project")
	_ = ctx.Param("projct") // MISTAKE param
	return nil
}

func (r *UpdateProject) Rules() validation.Rules {
	return validation.Rules{
		validation.Field(&r.Due, rule.Custom("datetime", "2006-01-02")),
		validation.Field(&r.Due, rule.Custom("datetme", "2006-01-02")), // MISTAKE rule
		validation.Field(&r.Code, rule.Custom("slug")),
	}
}

// Unvalidated is validated nowhere vet can see: its reads are not checked.
type Unvalidated struct{}

func (r *Unvalidated) PrepareForValidation(ctx *http.Context) error {
	_ = ctx.Param("anything")
	return nil
}

type Legacy struct {
	Name string ´json:"name"´
}

func (r *Legacy) Rules() map[string]string {
	return map[string]string{
		"name": "required,alpha",
		"nick": "requred", // MISTAKE rule
	}
}

func Register(v *validation.Validator) {
	_ = v.RegisterValidation("slug", func(validator.FieldLevel) bool { return true })
	_ = v.ValidateValue("x", "required,slug")
	_ = v.ValidateValue("x", "slgu") // MISTAKE rule
}
`,

	"app/settings/settings.go": `package settings

type Shop struct {
	PerPage       int ´config:"per_pge" default:"10"´ // MISTAKE config
	RetentionDays int ´config:"retention_days,required"´
	ProbeTimeout  string
	Mail          struct {
		Form string ´default:"x"´ // MISTAKE config
	}
}

type App struct {
	Name string ´config:"name,required"´
}

type Mail struct {
	From string ´env:"MAIL_FROM"´
}
`,

	"bootstrap/app.go": `package bootstrap

import (
	"example.test/shop/app/models"
	"example.test/shop/app/policies"
	"example.test/shop/app/settings"
	"github.com/genesysflow/go-genesys/auth"
	"github.com/genesysflow/go-genesys/config"
	"github.com/genesysflow/go-genesys/contracts"
)

var Policies = []auth.PolicyBinding{
	auth.PolicyFor[models.Project](&policies.ProjectPolicy{}),
}

var Bindings = []config.Binding{
	config.Bind[settings.Shop]("shop"),
	config.Bind[settings.App]("app"),
	config.Bind[settings.App]("ap"), // MISTAKE config
	config.Bind[settings.Mail]("mail"),
}

func Read(cfg contracts.Config) {
	_, _ = config.Section[settings.Shop](cfg, "shop")
}
`,

	"app/http/handlers/projects.go": `package handlers

import (
	"example.test/shop/app/http/requests"
	"example.test/shop/app/models"
	"github.com/genesysflow/go-genesys/auth"
	"github.com/genesysflow/go-genesys/database"
	"github.com/genesysflow/go-genesys/facades/config"
	"github.com/genesysflow/go-genesys/facades/db"
	"github.com/genesysflow/go-genesys/facades/route"
	"github.com/genesysflow/go-genesys/http"
	"github.com/genesysflow/go-genesys/query"
)

type Projects struct{}

func (p Projects) Show(ctx *http.Context) error {
	_, _ = http.BindModel[models.Project](ctx, "project")
	_, _ = http.BindModel[models.Project](ctx, "projct") // MISTAKE param
	_, _ = http.BindModelBy[models.Project](ctx, "project", "slug")
	_, _ = http.BindModelBy[models.Project](ctx, "project", "slgu") // MISTAKE column
	p.load(ctx)

	_ = route.URL("projects.show", map[string]any{"project": 1})
	_ = route.URL("projects.shw") // MISTAKE route
	_ = route.URL("projects.show", map[string]any{"projct": 1}) // MISTAKE param
	_ = route.URL("projects.show") // MISTAKE param
	_ = route.URL("projects.index", map[string]any{"page": 2})
	_ = ctx.RedirectToRoute("projects.edit", map[string]any{"project": 1})
	_, _ = route.URLFor("projects.show", map[string]any{"project": 1})
	_, _ = route.URLFor("projects.shw") // MISTAKE route
	_, _ = route.URLFor("projects.show", map[string]any{"projct": 1}) // MISTAKE param
	_, _ = ctx.URLFor("projects.show", map[string]any{"project": 1})
	_, _ = ctx.URLFor("projects.shw") // MISTAKE route
	_, _ = ctx.URLFor("projects.show") // MISTAKE param
	_, _ = ctx.SignedURL("projects.show", map[string]any{"project": 1})
	_, _ = ctx.SignedURL("projects.shw", map[string]any{"project": 1}) // MISTAKE route
	_, _ = route.SignedURL("projects.show") // MISTAKE param
	_, _ = route.TemporarySignedURL("projects.show", 60, map[string]any{"project": 1})
	_, _ = route.TemporarySignedURL("projects.show", 60, map[string]any{"projct": 1}) // MISTAKE param
	_, _ = route.TemporarySignedURL("projects.shw", 60) // MISTAKE route
	_ = http.NewResponse(ctx.FiberCtx()).RedirectRoute("projects.show", map[string]any{"project": 1})
	_ = http.NewResponse(ctx.FiberCtx()).RedirectRoute("projects.shw") // MISTAKE route
	_ = http.NewResponse(ctx.FiberCtx()).RedirectRoute("projects.edit") // MISTAKE param
	_ = ctx.Response().RedirectRoute("projects.edit", map[string]any{"project": 1})
	_ = ctx.Response().RedirectRoute("projects.edt", map[string]any{"project": 1}) // MISTAKE route
	_ = route.URL("boards.show", map[string]any{"board": 1})
	_ = route.URL("boards.edit", map[string]any{"bord": 1}) // MISTAKE param
	_ = route.URL("boards.create")
	_ = route.URL("cards.show", map[string]any{"card": 1})
	_ = route.URL("cards.edit") // MISTAKE route
	_, _ = auth.AuthorizedModel[models.Project](ctx, "project")
	_, _ = auth.AuthorizedModel[models.Project](ctx, "projct") // MISTAKE param
	_, _ = auth.AuthorizedModel[models.Project](ctx, "project", "slug")
	_, _ = auth.AuthorizedModel[models.Project](ctx, "project", "slgu") // MISTAKE column

	_ = config.GetInt("shop.retention_days")
	_ = config.GetInt("shop.retention_dayz") // MISTAKE config
	_ = config.GetString("app.name", "Shop")

	_, _ = db.Table("checks").Where("ok", true).Latest().Get()
	_, _ = db.Table("checks").Where("okk", true).Get() // MISTAKE column
	_, _ = db.Table(models.Checks.TableName()).Where("checks.created_at", ">", 1).Get()
	_, _ = db.Table(models.Checks.TableName()).OrderBy("created_att").Get() // MISTAKE column
	_, _ = db.Table("checks").Select("date(created_at) as day").GroupBy("day").OrderBy("day").Get()
	_, _ = db.Table("checks").SelectRaw("COUNT(*) AS n").Where("okk", true).GroupBy("ok").Get() // MISTAKE column
	_, _ = db.Table("checks").Join("users", "users.id", "=", "checks.user_id").Where("name", "x").Get()
	_, _ = db.Table("somewhere_else").Where("anything", 1).Get()

	_, _ = database.Query[models.Project]().WhereHas("Tasks", func(q *query.Builder) {
		q.Where("done", true).Where("tasks.project_id", ">", 0)
		q.Where("dnoe", true) // MISTAKE column
		q.Where("tasks.dnoe", true) // MISTAKE column
		q.Where("projects.slug", "x")
	}).Get()
	_, _ = database.Query[models.Project]().WhereHas("Tags", func(q *query.Builder) {
		q.Where("project_id", 1) // a pivot column
	}).Get()
	return nil
}

// load binds under whichever route its caller serves: not checked.
func (Projects) load(ctx *http.Context) {
	_, _ = http.BindModel[models.Project](ctx, "anything")
}

// Tasks serves a project's tasks and the caller's own: it binds only
// where the route has the parameter.
func (Projects) Tasks(ctx *http.Context) error {
	if ctx.Param("project") != "" {
		_, err := http.BindModel[models.Project](ctx, "project")
		return err
	}
	return nil
}

func (Projects) Edit(ctx *http.Context) error { return nil }

func (Projects) Update(ctx *http.Context) error {
	_, err := http.ValidateRequest[requests.UpdateProject](ctx)
	_ = ctx.Param("project")
	_ = ctx.ParamInt("projet") // MISTAKE param
	return err
}

// Gatekeeping checks abilities by name against ProjectPolicy, the one
// policy registered for models.Project.
func Gatekeeping(ctx *http.Context, gate *auth.Gate, user auth.Authenticatable) {
	project := &models.Project{}
	var task models.Task
	_ = ctx.Can("update", project)
	_ = ctx.Can("updte", project) // MISTAKE ability
	_ = ctx.Cannot("viewAny", project) || ctx.Can("view_any", project) || ctx.Can("view-any", *project)
	_ = ctx.Authorize("owner", project) // MISTAKE ability
	_ = ctx.Authorize("publish", project)
	_ = ctx.Can("anything", task)
	_ = ctx.Can("anything", any(project))
	_ = gate.Allows(user, "update", project)
	_ = gate.Denies(user, "destory", project) // MISTAKE ability
	gate.Define("publish", func(auth.Authenticatable, ...any) bool { return true })
}

func (Projects) Destroy(ctx *http.Context) error { return nil }
func (Projects) Index(ctx *http.Context) error   { return nil }

// Boards is a resource controller.
type Boards struct{}

func (Boards) Index(ctx *http.Context) error   { return nil }
func (Boards) Create(ctx *http.Context) error  { return nil }
func (Boards) Store(ctx *http.Context) error   { return nil }
func (Boards) Show(ctx *http.Context) error    { return nil }
func (Boards) Edit(ctx *http.Context) error    { return nil }
func (Boards) Update(ctx *http.Context) error  { return nil }
func (Boards) Destroy(ctx *http.Context) error { return nil }

// Home is a handler factory.
func Home(greeting string) http.HandlerFunc {
	return func(ctx *http.Context) error {
		_, err := http.BindModel[models.Project](ctx, "project") // MISTAKE param
		return err
	}
}
`,

	"routes/web.go": `package routes

import (
	"example.test/shop/app/http/handlers"
	"example.test/shop/app/models"
	"example.test/shop/app/policies"
	"github.com/genesysflow/go-genesys/auth"
	"github.com/genesysflow/go-genesys/http"
)

func Web(r *http.Router) {
	p := handlers.Projects{}
	r.Get("/projects", p.Index).Name("projects.index")
	r.Get("/projects/{project}/tasks", p.Tasks)
	r.Get("/my/tasks", p.Tasks)
	r.Get("/projects/{project}", p.Show).Name("projects.show")
	r.Head("/projects/{project}", p.Show).Name("projects.show")
	r.Get("/projects/{project}/edit", p.Edit).Name("projects.edit")
	r.Put("/projects/{project}", p.Update).Name("projects.update")
	r.Delete("/tasks/{task}", p.Destroy).Name("projects.update") // MISTAKE route
	r.Get("/", handlers.Home("hi"))
	r.ResourceParam("boards", "board", handlers.Boards{})
	r.APIResourceParam("cards", "card", handlers.Boards{})

	r.Get("/inline/{project}", func(ctx *http.Context) error {
		_, err := http.BindModel[models.Project](ctx, "project")
		return err
	})
	r.Get("/inline/{id}", func(ctx *http.Context) error {
		_, err := http.BindModel[models.Project](ctx, "prject") // MISTAKE param
		return err
	})

	can := func(ability func(*policies.ProjectPolicy, auth.Authenticatable, *models.Project) bool) http.MiddlewareFunc {
		return auth.Authorize(ability, "projet") // MISTAKE authorize
	}
	r.Get("/projects/{project}/settings", p.Edit, can((*policies.ProjectPolicy).Update))
	r.Get("/projects/{project}/members", p.Edit, can((*policies.ProjectPolicy).Update))

	guard := func(ability func(*policies.ProjectPolicy, auth.Authenticatable, *models.Project) bool, param string) http.MiddlewareFunc {
		return auth.Authorize(ability, param, "slug")
	}
	r.Get("/p/{project}", p.Edit, guard((*policies.ProjectPolicy).Update, "project"))
	r.Get("/q/{project}", p.Edit, guard((*policies.ProjectPolicy).Update, "projcet")) // MISTAKE authorize
	r.Get("/s/{project}", p.Edit, auth.Authorize((*policies.ProjectPolicy).Update, "project", "slgu")) // MISTAKE column
}
`,

	"app/console/commands.go": `package console

import (
	"github.com/genesysflow/go-genesys/console/cli"
	"github.com/genesysflow/go-genesys/schedule"
)

func Check() *cli.Command {
	return &cli.Command{
		Name:      "shop:check",
		Arguments: []cli.Argument{{Name: "url", Required: true}},
		Options: []cli.Option{
			{Name: "interval", Default: "60"},
			{Name: "since", TakesValue: true},
			{Name: "fresh"},
		},
		Handle: func(c *cli.Context) error {
			_ = c.Argument("url")
			_ = c.Argument("ur") // MISTAKE option
			_ = c.Option("interval") + c.Option("since")
			_ = c.IntOption("intervall") // MISTAKE option
			_ = c.BoolOption("fresh") || c.BoolOption("no-interaction")
			_ = c.Option("fresh") // MISTAKE option
			_ = c.BoolOption("since") // MISTAKE option
			return nil
		},
	}
}

func Schedule(s *schedule.Schedule) {
	run := func() error { return nil }
	s.Call(run).Cron("*/5 * * * *")
	s.Call(run).Cron("*/5 * * *") // MISTAKE schedule
	s.Call(run).DailyAt("03:00").Timezone("Europe/Berlin")
	s.Call(run).DailyAt("03:60") // MISTAKE schedule
	s.Call(run).Timezone("Europe/Berln") // MISTAKE schedule
	s.Call(run).Between("09:00", "17:00")
	s.Call(run).WeeklyOn(1, "25:00") // MISTAKE schedule
}
`,

	"app/events/events.go": `package events

import (
	"github.com/genesysflow/go-genesys/events"
	"github.com/genesysflow/go-genesys/facades/event"
)

type MonitorWentDown struct{}

func (MonitorWentDown) Name() string { return "monitor_went_down" }

type Emitted struct{}

func Listen(d *events.Dispatcher) {
	listener := func(events.Event) error { return nil }
	d.Listen("monitor_went_down", listener)
	d.Listen("monitor_went_dwn", listener) // MISTAKE event
	d.Listen("monitor.*", listener)
	event.Listen("example.test/shop/app/events.Emitted", listener)
	event.Listen("example.test/shop/app/events.Emited", listener) // MISTAKE event
}
`,
}

func writeApp(t *testing.T, files map[string]string) string {
	t.Helper()
	root := repoRoot(t)
	dir := t.TempDir()
	all := map[string]string{
		"go.mod": "module example.test/shop\n\ngo 1.26\n\nrequire github.com/genesysflow/go-genesys v0.0.0\n\n" +
			"replace github.com/genesysflow/go-genesys => " + root + "\n",
	}
	sum, err := os.ReadFile(filepath.Join(root, "go.sum"))
	require.NoError(t, err)
	all["go.sum"] = string(sum)
	for name, content := range files {
		all[name] = strings.ReplaceAll(content, "´", "`")
	}
	for name, content := range all {
		path := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	}
	return dir
}

var marker = regexp.MustCompile(`MISTAKE (\w+)`)

// markers lists the lines of the app's files that hold a mistake, as
// "file:line" to the check that reports it.
func markers(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		defer file.Close()
		rel, _ := filepath.Rel(dir, path)
		scanner := bufio.NewScanner(file)
		for line := 1; scanner.Scan(); line++ {
			if m := marker.FindStringSubmatch(scanner.Text()); m != nil {
				out[fmt.Sprintf("%s:%d", rel, line)] = m[1]
			}
		}
		return scanner.Err()
	})
	require.NoError(t, err)
	return out
}

func TestEachMistakeAcrossPackagesIsReportedOnce(t *testing.T) {
	if testing.Short() {
		t.Skip("type-checks a module")
	}
	dir := writeApp(t, shop)
	report, err := Run(dir, offlineTemp())
	require.NoError(t, err)

	want := markers(t, dir)
	got := map[string]string{}
	for _, f := range report.Findings {
		assert.False(t, filepath.IsAbs(f.Pos.Filename), "%s is printed with an absolute path", f)
		key := fmt.Sprintf("%s:%d", f.Pos.Filename, f.Pos.Line)
		check, marked := want[key]
		if !assert.True(t, marked, "reported %s, which is not a seeded mistake", f) {
			continue
		}
		assert.Equal(t, check, f.Check, "%s", f)
		assert.NotContains(t, got, key, "reported twice: %s", f)
		got[key] = f.Check
	}
	var missed []string
	for key, check := range want {
		if _, ok := got[key]; !ok {
			missed = append(missed, key+" ("+check+")")
		}
	}
	sort.Strings(missed)
	assert.Empty(t, missed, "seeded mistakes not reported")
	assert.Empty(t, report.Skipped)
}

// keyNames has fields of the shapes a key is derived from.
type keyNames struct {
	URL, MaxIdleConns, FromAddress, HTTPTimeout, PerPage, ID, APIKey, OAuth2Client string
}

// The config check mirrors the config package's reading of a field's
// key: each field reads back the key the copy derives for it.
func TestConfigKeysMatchTheConfigPackage(t *testing.T) {
	fields := reflect.TypeFor[keyNames]()
	cfg := config.New()
	for i := range fields.NumField() {
		name := fields.Field(i).Name
		cfg.Set("section."+configSnakeCase(name), name)
	}
	section, err := config.Section[keyNames](cfg, "section")
	require.NoError(t, err)
	value := reflect.ValueOf(section)
	for i := range fields.NumField() {
		assert.Equal(t, fields.Field(i).Name, value.Field(i).String(), "the key vet derives for %s", fields.Field(i).Name)
	}
}

type (
	Category   struct{}
	BlogPost   struct{}
	Person     struct{}
	Status     struct{}
	HTTPLog    struct{}
	OrderItems struct{}
)

// The table check mirrors the database package's table naming.
func TestTableNamesMatchTheDatabasePackage(t *testing.T) {
	assert.Equal(t, database.TableNameFor[Category](), inflectTable("Category"))
	assert.Equal(t, database.TableNameFor[BlogPost](), inflectTable("BlogPost"))
	assert.Equal(t, database.TableNameFor[Person](), inflectTable("Person"))
	assert.Equal(t, database.TableNameFor[Status](), inflectTable("Status"))
	assert.Equal(t, database.TableNameFor[HTTPLog](), inflectTable("HTTPLog"))
	assert.Equal(t, database.TableNameFor[OrderItems](), inflectTable("OrderItems"))
}

// open is the same kinds of names where the set they belong to is open:
// a name built at run time, a handler that also runs outside its route,
// a section something sets, routes in two functions that may sit under
// different prefixes, flags added to the cobra command directly, a table
// a migration names at run time. Nothing in it is reported.
var open = map[string]string{
	"config/app.yaml": "name: Open\n",
	"app/app.go": `package app

import (
	"github.com/genesysflow/go-genesys/config"
	"github.com/genesysflow/go-genesys/console/cli"
	"github.com/genesysflow/go-genesys/contracts"
	"github.com/genesysflow/go-genesys/database"
	"github.com/genesysflow/go-genesys/database/schema"
	"github.com/genesysflow/go-genesys/events"
	"github.com/genesysflow/go-genesys/facades/db"
	"github.com/genesysflow/go-genesys/http"
)

type Dynamic struct{ name string }

func (d Dynamic) Name() string { return d.name }

func Listen(d *events.Dispatcher) {
	d.Listen("anything_at_all", func(events.Event) error { return nil })
}

type Section struct{ Name string }

func Configure(cfg contracts.Config) config.Binding {
	cfg.Set("ap.name", "x")
	return config.Bind[Section]("ap")
}

type Project struct {
	database.Model
	Tags []*Tag ´rel:"belongsToMany,pivot:project_tagz"´
}

type Tag struct{ database.Model }

type Projects struct{}

func (Projects) Show(ctx *http.Context) error {
	_, err := http.BindModel[Project](ctx, "anything")
	return err
}

// Other runs Show under its own route, which has the parameter.
func Other(ctx *http.Context) error { return Projects{}.Show(ctx) }

func Routes(r *http.Router) {
	r.Get("/x", Projects{}.Show)
	r.Get("/a", Other).Name("dup")
}

func More(r *http.Router, prefix string) {
	r.Get("/b", Other).Name("dup")
	r.Prefix(prefix).Group(func(r *http.Router) {
		r.Get("/z", func(ctx *http.Context) error {
			_, err := http.BindModel[Project](ctx, "team")
			return err
		})
	})
}

func Commands(options []cli.Option) []*cli.Command {
	return []*cli.Command{
		{Name: "x", Handle: func(c *cli.Context) error {
			c.Cobra().Flags().String("extra", "", "")
			_ = c.Option("extra")
			return nil
		}},
		{Name: "y", Options: options, Handle: func(c *cli.Context) error {
			_ = c.Option("whatever")
			return nil
		}},
	}
}

func Up(b *schema.Builder, name string) {
	_ = b.Create("tags", nil)
	_ = b.Create(name, nil)
}

func Rows(table string) {
	_, _ = db.Table(table).Where("whatever", 1).Get()
}
`,
}

func TestOpenNamesAreLeftAlone(t *testing.T) {
	if testing.Short() {
		t.Skip("type-checks a module")
	}
	dir := writeApp(t, open)
	report, err := Run(dir, offlineTemp())
	require.NoError(t, err)
	assert.Empty(t, report.Findings)
	require.Len(t, report.Skipped, 1)
	assert.Contains(t, report.Skipped[0], "event names: app/app.go:")
}

// openStrings names rules, abilities and parameters vet cannot settle: a
// rule registered under a computed name, a policy registered through a
// type parameter, and a form request validated through a generic helper.
var openStrings = map[string]string{
	"app/app.go": `package app

import (
	"github.com/genesysflow/go-genesys/auth"
	"github.com/genesysflow/go-genesys/http"
	"github.com/genesysflow/go-genesys/validation"
	"github.com/go-playground/validator/v10"
)

type Post struct{ ID int64 }

type PostPolicy struct{}

func (PostPolicy) Update(auth.Authenticatable, *Post) bool { return true }

func Register[M any, P any](policy P) auth.PolicyBinding { return auth.PolicyFor[M](policy) }

var Policies = []auth.PolicyBinding{Register[Post](&PostPolicy{})}

func Rules(v *validation.Validator, name string) {
	_ = v.RegisterValidation(name, func(validator.FieldLevel) bool { return true })
}

type Form struct {
	Code string ´json:"code" validate:"whatever_the_app_registers"´
}

func (f *Form) PrepareForValidation(ctx *http.Context) error {
	_ = ctx.Param("anything")
	return nil
}

func validated[T any](ctx *http.Context) (*T, error) { return http.ValidateRequest[T](ctx) }

func Show(ctx *http.Context) error {
	_, err := validated[Form](ctx)
	_ = ctx.Can("publish", &Post{})
	return err
}

func Routes(r *http.Router) {
	r.Get("/posts/{post}", Show)
}
`,
}

func TestOpenRulesAbilitiesAndFormsAreLeftAlone(t *testing.T) {
	if testing.Short() {
		t.Skip("type-checks a module")
	}
	dir := writeApp(t, openStrings)
	report, err := Run(dir, offlineTemp())
	require.NoError(t, err)
	assert.Empty(t, report.Findings)
	require.Len(t, report.Skipped, 2)
	assert.Contains(t, report.Skipped[0], "validation rules: app/app.go:")
	assert.Contains(t, report.Skipped[1], "gate abilities: a policy is registered for a model or with a policy vet cannot name")
}
