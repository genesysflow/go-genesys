package schedule_test

import (
	"testing"
	"time"

	"github.com/genesysflow/go-genesys/clock"
	"github.com/genesysflow/go-genesys/schedule"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every way of writing a schedule that can never fire is reported by
// Schedule.Err, naming the task, so the application can refuse to boot
// instead of the task silently never running.
func TestInvalidSchedulesAreReported(t *testing.T) {
	noop := func() error { return nil }
	cases := map[string]func(s *schedule.Schedule) *schedule.Event{
		"four fields":       func(s *schedule.Schedule) *schedule.Event { return s.Call(noop).Cron("* * * *") },
		"day of week 8":     func(s *schedule.Schedule) *schedule.Event { return s.Call(noop).Cron("*/1 * * * 8") },
		"minute 60":         func(s *schedule.Schedule) *schedule.Event { return s.Call(noop).DailyAt("03:60") },
		"weekly bad time":   func(s *schedule.Schedule) *schedule.Event { return s.Call(noop).WeeklyOn(1, "8am") },
		"unknown zone":      func(s *schedule.Schedule) *schedule.Event { return s.Call(noop).Daily().Timezone("Europe/Berln") },
		"between bad clock": func(s *schedule.Schedule) *schedule.Event { return s.Call(noop).Hourly().Between("9", "17:00") },
		"nothing to run":    func(s *schedule.Schedule) *schedule.Event { return s.Call(nil).Daily() },
	}
	for name, build := range cases {
		t.Run(name, func(t *testing.T) {
			s := schedule.New()
			s.Call(noop).Daily().Description("fine")
			event := build(s).Description("broken task")

			require.Error(t, event.Err())
			err := s.Err()
			require.Error(t, err)
			assert.Contains(t, err.Error(), `"broken task"`, "the error names the task")
			assert.NotContains(t, err.Error(), `"fine"`)
		})
	}
}

func TestValidScheduleHasNoError(t *testing.T) {
	s := schedule.New()
	s.Call(func() error { return nil }).DailyAt("03:00").Timezone("UTC").Between("01:00", "05:00")
	assert.NoError(t, s.Err())
}

// A failed Cron must not leave the previous expression behind for
// listings to show as though it were the schedule.
func TestInvalidCronDoesNotKeepThePreviousExpression(t *testing.T) {
	s := schedule.New()
	event := s.Call(func() error { return nil }).Cron("* * * *")
	assert.NotEqual(t, "* * * * *", event.Expression())
}

// An unnamed broken task is named by its position.
func TestUnnamedInvalidTaskIsNumbered(t *testing.T) {
	s := schedule.New()
	s.Call(func() error { return nil }).Daily()
	s.Call(func() error { return nil }).Cron("bad")
	require.Error(t, s.Err())
	assert.Contains(t, s.Err().Error(), "#2")
}

// RunDue at a frozen clock - what schedule:run evaluates now.
func TestRunDueUsesTheGivenTime(t *testing.T) {
	clock.Freeze(t, time.Date(2026, 8, 17, 3, 0, 0, 0, time.UTC))
	s := schedule.New()
	ran := false
	s.Call(func() error { ran = true; return nil }).DailyAt("03:00")
	s.RunDue(clock.Now())
	assert.True(t, ran)
}
