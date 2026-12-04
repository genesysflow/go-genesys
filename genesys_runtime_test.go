package genesys

import (
	"errors"
	"io"
	"os"
	"testing"

	"github.com/genesysflow/go-genesys/auth"
	"github.com/genesysflow/go-genesys/console"
	"github.com/genesysflow/go-genesys/console/cli"
	"github.com/genesysflow/go-genesys/container"
	"github.com/genesysflow/go-genesys/schedule"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A WithSchedule task that could never run stops the application at
// boot, naming the task.
func TestConfigureRefusesAnInvalidSchedule(t *testing.T) {
	for name, define := range map[string]func(s *schedule.Schedule){
		"cron": func(s *schedule.Schedule) {
			s.Call(func() error { return nil }).Cron("*/1 * * * 8").Description("broken")
		},
		"time": func(s *schedule.Schedule) { s.Call(func() error { return nil }).DailyAt("03:60").Description("broken") },
		"timezone": func(s *schedule.Schedule) {
			s.Call(func() error { return nil }).Daily().Timezone("Europe/Berln").Description("broken")
		},
	} {
		t.Run(name, func(t *testing.T) {
			app := Configure(t.TempDir()).WithSchedule(define).Create()
			err := app.Boot()
			require.Error(t, err)
			assert.Contains(t, err.Error(), `scheduled task "broken"`)
		})
	}
}

// run hands Run a command's error marked as printed by the kernel, so
// Run does not print it a second time; a boot error it prints itself.
func TestRunPrintsACommandErrorOnlyOnce(t *testing.T) {
	app := Configure(t.TempDir()).
		WithCommands(&cli.Command{Name: "fails", Handle: func(*cli.Context) error { return errors.New("boom") }}).
		Create()
	kernel := container.MustResolve[*console.Kernel](app)
	kernel.RootCommand().SetErr(io.Discard)

	previous := os.Args
	os.Args = []string{"app", "fails"}
	t.Cleanup(func() { os.Args = previous })

	err := run(app)
	require.Error(t, err)
	var reported *printedError
	assert.True(t, errors.As(err, &reported))
}

type policyPost struct{ ID int64 }
type policyProject struct{ ID int64 }

type postPolicy struct{}

func (postPolicy) Update(user auth.Authenticatable, post *policyPost) bool { return post.ID == 1 }

// WithPolicies registers each policy on the gate before any provider
// boots; one bound to the wrong model stops the boot.
func TestConfigureWithPolicies(t *testing.T) {
	app := Configure(t.TempDir()).WithPolicies(auth.PolicyFor[policyPost](postPolicy{})).Create()
	require.NoError(t, app.Boot())
	gate := container.MustResolve[*auth.Gate](app)
	assert.True(t, gate.Allows(nil, "update", &policyPost{ID: 1}))
	assert.False(t, gate.Allows(nil, "update", &policyPost{ID: 2}))

	app = Configure(t.TempDir()).WithPolicies(auth.PolicyFor[policyProject](postPolicy{})).Create()
	err := app.Boot()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "is registered for genesys.policyProject")
}
