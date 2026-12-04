package providers_test

import (
	"testing"

	"github.com/genesysflow/go-genesys/container"
	"github.com/genesysflow/go-genesys/foundation"
	"github.com/genesysflow/go-genesys/providers"
	"github.com/genesysflow/go-genesys/schedule"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A schedule with a task that can never run stops the application at
// boot, naming the task - not a task that silently never comes due.
func TestScheduleProviderRefusesAnInvalidSchedule(t *testing.T) {
	app := foundation.New(t.TempDir())
	require.NoError(t, app.Register(&providers.ScheduleServiceProvider{
		Define: func(s *schedule.Schedule) {
			s.Call(func() error { return nil }).DailyAt("03:60").Description("nightly report")
		},
	}))

	err := app.Boot()
	require.Error(t, err)
	assert.Contains(t, err.Error(), `scheduled task "nightly report"`)
	assert.Contains(t, err.Error(), `DailyAt expects HH:MM, got "03:60"`)
}

// Tasks reach the application - and what it binds, typed configuration
// included - through the schedule.
func TestScheduleProviderGivesTheScheduleTheApplication(t *testing.T) {
	app := foundation.New(t.TempDir())
	require.NoError(t, app.Register(&providers.ScheduleServiceProvider{}))
	require.NoError(t, app.Boot())

	scheduler := container.MustResolve[*schedule.Schedule](app)
	assert.Same(t, app, scheduler.App())
}
