package commands

import (
	"bytes"
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/genesysflow/go-genesys/clock"
	"github.com/genesysflow/go-genesys/database/migrations"
	"github.com/genesysflow/go-genesys/database/schema"
	"github.com/genesysflow/go-genesys/database/seed"
	"github.com/genesysflow/go-genesys/queue"
	"github.com/genesysflow/go-genesys/schedule"
	"github.com/genesysflow/go-genesys/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

func TestWriteAppKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".env")

	// Creates the file when missing.
	require.NoError(t, writeAppKey(path, "base64:first"))
	content, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "APP_KEY=base64:first\n", string(content))

	// Replaces an existing APP_KEY line, keeping other lines.
	require.NoError(t, os.WriteFile(path, []byte("APP_ENV=local\nAPP_KEY=old\nDB=x\n"), 0o600))
	require.NoError(t, writeAppKey(path, "base64:second"))
	content, _ = os.ReadFile(path)
	assert.Equal(t, "APP_ENV=local\nAPP_KEY=base64:second\nDB=x\n", string(content))

	// Appends when no APP_KEY exists (adding the missing trailing newline).
	require.NoError(t, os.WriteFile(path, []byte("APP_ENV=local"), 0o600))
	require.NoError(t, writeAppKey(path, "base64:third"))
	content, _ = os.ReadFile(path)
	assert.Equal(t, "APP_ENV=local\nAPP_KEY=base64:third\n", string(content))
}

func TestKeyGenerateCommandWritesEnv(t *testing.T) {
	app := testutil.NewMockApplication()
	envPath := filepath.Join(t.TempDir(), ".env")

	cmd := KeyGenerateCommand(app)
	cmd.SetArgs([]string{"--env", envPath})
	require.NoError(t, cmd.Execute())

	content, err := os.ReadFile(envPath)
	require.NoError(t, err)
	assert.Contains(t, string(content), "APP_KEY=base64:")
}

func TestMakeGeneratorCommands(t *testing.T) {
	app := testutil.NewMockApplication()
	base := t.TempDir()
	app.SetBasePath(base)

	cases := []struct {
		cmd      func() error
		expected string
		contains string
	}{
		{runGen(MakeJobCommand(app), "SendEmail"), "app/jobs/send_email.go", "type SendEmail struct"},
		{runGen(MakeEventCommand(app), "OrderShipped"), "app/events/order_shipped.go", "type OrderShipped struct"},
		{runGen(MakeListenerCommand(app), "SendReceipt"), "app/listeners/send_receipt.go", "func SendReceipt"},
		{runGen(MakeSeederCommand(app), "Users"), "database/seeders/users_seeder.go", "func UsersSeeder"},
		{runGen(MakeRequestCommand(app), "StoreUser"), "app/requests/store_user_request.go", "type StoreUserRequest struct"},
		{runGen(MakeCommandCommand(app), "SyncOrders"), "app/console/sync_orders.go", `Name:        "sync:orders"`},
	}

	for _, tc := range cases {
		require.NoError(t, tc.cmd())
		content, err := os.ReadFile(filepath.Join(base, filepath.FromSlash(tc.expected)))
		require.NoError(t, err, "expected %s to exist", tc.expected)
		assert.Contains(t, string(content), tc.contains)
	}

	// Generating the same file twice fails instead of overwriting.
	assert.ErrorContains(t, runGen(MakeJobCommand(app), "SendEmail")(), "already exists")
}

func runGen(cmd interface{ SetArgs([]string) }, name string) func() error {
	type executable interface {
		SetArgs([]string)
		Execute() error
	}
	e := cmd.(executable)
	return func() error {
		e.SetArgs([]string{name})
		return e.Execute()
	}
}

// --- migrate:reset / migrate:fresh over a real sqlite migrator ---

type widgetsMigration struct{}

func (m *widgetsMigration) Name() string { return "2026_01_01_000000_create_widgets" }
func (m *widgetsMigration) Up(b *schema.Builder) error {
	return b.Create("widgets", func(t *schema.Blueprint) {
		t.ID()
		t.String("name", 255)
	})
}
func (m *widgetsMigration) Down(b *schema.Builder) error { return b.Drop("widgets") }

func migratorApp(t *testing.T) (*testutil.MockApplication, *sql.DB) {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })

	migrator := migrations.NewMigrator(db, "sqlite", []migrations.Migration{&widgetsMigration{}}, nil)
	app := testutil.NewMockApplication()
	require.NoError(t, app.InstanceType(migrator))
	return app, db
}

func widgetTableExists(t *testing.T, db *sql.DB) bool {
	t.Helper()
	var count int
	require.NoError(t, db.QueryRow(
		"SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='widgets'").Scan(&count))
	return count > 0
}

func TestMigrateFreshAndResetCommands(t *testing.T) {
	app, db := migratorApp(t)

	require.NoError(t, MigrateFreshCommand(app).Execute())
	assert.True(t, widgetTableExists(t, db))

	require.NoError(t, MigrateResetCommand(app).Execute())
	assert.False(t, widgetTableExists(t, db))

	// Fresh from a reset state re-creates everything.
	require.NoError(t, MigrateFreshCommand(app).Execute())
	assert.True(t, widgetTableExists(t, db))
}

// --- db:seed ---

func TestDbSeedCommand(t *testing.T) {
	var ran []string
	runner := seed.NewRunner()
	runner.AddFunc("users", func() error { ran = append(ran, "users"); return nil })
	runner.AddFunc("posts", func() error { ran = append(ran, "posts"); return nil })

	app := testutil.NewMockApplication()
	require.NoError(t, app.InstanceType(runner))

	require.NoError(t, DbSeedCommand(app).Execute())
	assert.Equal(t, []string{"users", "posts"}, ran)

	ran = nil
	cmd := DbSeedCommand(app)
	cmd.SetArgs([]string{"--seeder", "posts"})
	require.NoError(t, cmd.Execute())
	assert.Equal(t, []string{"posts"}, ran)
}

// --- queue commands over the memory driver ---

type noopJob struct{}

func (j *noopJob) Handle() error { return nil }

func TestQueueCommands(t *testing.T) {
	queue.Register[noopJob]()

	manager := queue.NewManager()
	memory := queue.NewMemoryQueue()
	manager.Register("memory", memory)
	manager.SetDefaultConnection("memory")

	app := testutil.NewMockApplication()
	require.NoError(t, app.InstanceType(manager))

	// Work through the queued job with --stop-when-empty.
	require.NoError(t, memory.Push(&noopJob{}))
	work := QueueWorkCommand(app)
	work.SetArgs([]string{"--stop-when-empty"})
	require.NoError(t, work.Execute())
	assertMemorySize(t, memory, "", 0)

	// queue:failed on an empty failed list succeeds.
	require.NoError(t, QueueFailedCommand(app).Execute())

	// queue:retry rejects garbage ids.
	retry := QueueRetryCommand(app)
	retry.SetArgs([]string{"not-a-number"})
	assert.ErrorContains(t, retry.Execute(), "invalid job id")

	// The sync driver cannot run workers.
	manager.SetDefaultConnection("sync")
	work = QueueWorkCommand(app)
	work.SetArgs([]string{"--once"})
	err := work.Execute()
	assert.ErrorContains(t, err, "does not support workers")
}

// --- schedule commands ---

func TestScheduleCommands(t *testing.T) {
	ran := false
	scheduler := schedule.New()
	scheduler.Call(func() error { ran = true; return nil }).EveryMinute().Description("tick")

	app := testutil.NewMockApplication()
	require.NoError(t, app.InstanceType(scheduler))

	require.NoError(t, ScheduleListCommand(app).Execute())
	require.NoError(t, ScheduleRunCommand(app).Execute())
	assert.True(t, ran, "an every-minute task is always due")
}

// --- about ---

func TestAboutCommand(t *testing.T) {
	app := testutil.NewMockApplication()
	require.NoError(t, AboutCommand(app).Execute())
}

// Guard against generator paths escaping the base directory.
func TestGeneratorNamesAreSanitised(t *testing.T) {
	app := testutil.NewMockApplication()
	base := t.TempDir()
	app.SetBasePath(base)

	cmd := MakeJobCommand(app)
	cmd.SetArgs([]string{"weird name-here"})
	require.NoError(t, cmd.Execute())

	// PascalCase + snake_case sanitisation keeps the file inside app/jobs.
	entries, err := os.ReadDir(filepath.Join(base, "app", "jobs"))
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.False(t, strings.Contains(entries[0].Name(), " "))
}

func TestQueueWorkPriorityListIsTrimmed(t *testing.T) {
	queue.Register[noopJob]()

	manager := queue.NewManager()
	memory := queue.NewMemoryQueue()
	manager.Register("memory", memory)
	manager.SetDefaultConnection("memory")

	app := testutil.NewMockApplication()
	require.NoError(t, app.InstanceType(manager))

	// Jobs on both queues; a sloppy comma list with spaces must still
	// drain both (untrimmed " default" would poll a nonexistent queue).
	require.NoError(t, queue.PushOn(memory, "high", &noopJob{}))
	require.NoError(t, queue.PushOn(memory, "default", &noopJob{}))

	work := QueueWorkCommand(app)
	work.SetArgs([]string{"--queue", "high, default", "--stop-when-empty"})
	require.NoError(t, work.Execute())

	assertMemorySize(t, memory, "high", 0)
	assertMemorySize(t, memory, "default", 0)
}

// assertMemorySize checks a queue's size, failing on a driver error
// rather than reading it as an empty queue.
func assertMemorySize(t *testing.T, q *queue.MemoryQueue, name string, expected int64) {
	t.Helper()
	size, err := q.Size(name)
	require.NoError(t, err)
	assert.Equal(t, expected, size)
}

// schedule:run evaluates the application's clock, so a test that freezes
// it at 03:00 sees the 03:00 task run.
func TestScheduleRunUsesTheApplicationClock(t *testing.T) {
	clock.Freeze(t, time.Date(2026, 8, 17, 3, 0, 0, 0, time.UTC))

	ran := false
	scheduler := schedule.New()
	scheduler.Call(func() error { ran = true; return nil }).DailyAt("03:00").Description("nightly")

	app := testutil.NewMockApplication()
	require.NoError(t, app.InstanceType(scheduler))

	cmd := ScheduleRunCommand(app)
	var out bytes.Buffer
	cmd.SetOut(&out)
	require.NoError(t, cmd.Execute())
	assert.True(t, ran, "the 03:00 task is due at a clock frozen at 03:00")
	assert.Contains(t, out.String(), "OK   nightly")
}

// An invalid task is listed as invalid, with the reason - not under the
// expression it happened to have before - and schedule:run reports it
// rather than "No scheduled tasks are due."
func TestScheduleCommandsReportInvalidTasks(t *testing.T) {
	scheduler := schedule.New()
	scheduler.Call(func() error { return nil }).Cron("* * * *").Description("four fields")
	scheduler.Call(func() error { return nil }).Daily().Timezone("Europe/Berln").Description("bad zone")

	app := testutil.NewMockApplication()
	require.NoError(t, app.InstanceType(scheduler))

	list := ScheduleListCommand(app)
	var out bytes.Buffer
	list.SetOut(&out)
	require.NoError(t, list.Execute())
	assert.NotContains(t, out.String(), "* * * * *")
	assert.Contains(t, out.String(), "INVALID: schedule: cron expression must have 5 fields")
	assert.Contains(t, out.String(), `INVALID: schedule: unknown timezone "Europe/Berln"`)

	run := ScheduleRunCommand(app)
	run.SetOut(io.Discard)
	err := run.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), `"four fields"`)
	assert.Contains(t, err.Error(), `"bad zone"`)
}

type flakyJob struct{}

func (j *flakyJob) Handle() error { return errors.New("smtp timeout") }

type doomedJob struct{}

func (j *doomedJob) Handle() error { return errors.New("no such user") }
func (j *doomedJob) Tries() int    { return 1 }

// queue:work prints a line per job - done, retried, failed - as
// Laravel's does, on --once and --stop-when-empty too; --quiet prints
// none, but still reports a failure.
func TestQueueWorkPrintsALinePerJob(t *testing.T) {
	queue.Register[noopJob]()
	queue.Register[flakyJob]()
	queue.Register[doomedJob]()

	work := func(t *testing.T, push []queue.Job, args ...string) (string, string) {
		t.Helper()
		manager := queue.NewManager()
		memory := queue.NewMemoryQueue()
		manager.Register("memory", memory)
		manager.SetDefaultConnection("memory")
		app := testutil.NewMockApplication()
		require.NoError(t, app.InstanceType(manager))
		for _, job := range push {
			require.NoError(t, memory.Push(job))
		}

		cmd := QueueWorkCommand(app)
		var out, errOut bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&errOut)
		cmd.SetArgs(args)
		require.NoError(t, cmd.Execute())
		return out.String(), errOut.String()
	}

	t.Run("stop-when-empty", func(t *testing.T) {
		out, errOut := work(t, []queue.Job{&noopJob{}, &flakyJob{}, &doomedJob{}}, "--stop-when-empty")
		lines := strings.Split(strings.TrimSpace(out), "\n")
		require.Len(t, lines, 3, out)
		assert.Regexp(t, `^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d \S+noopJob DONE \S+$`, lines[0])
		assert.Regexp(t, `flakyJob RETRY attempt 1 of 3, again in 5s: smtp timeout$`, lines[1])
		assert.Regexp(t, `doomedJob FAIL attempt 1 of 1: no such user$`, lines[2])
		assert.Empty(t, errOut, "a job's failure is on its line, not repeated")
	})

	t.Run("once", func(t *testing.T) {
		out, _ := work(t, []queue.Job{&noopJob{}, &noopJob{}}, "--once")
		assert.Equal(t, 1, strings.Count(out, " DONE "), out)
	})

	t.Run("quiet", func(t *testing.T) {
		out, errOut := work(t, []queue.Job{&noopJob{}, &doomedJob{}}, "--stop-when-empty", "--quiet")
		assert.Empty(t, out)
		assert.Contains(t, errOut, "no such user")
	})
}
