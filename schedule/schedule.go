// Package schedule provides Laravel-style task scheduling. Define the
// schedule once, then drive it with `genesys schedule:run` from system cron
// (every minute) or keep `genesys schedule:work` running.
package schedule

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/genesysflow/go-genesys/cache"
	"github.com/genesysflow/go-genesys/clock"
	"github.com/genesysflow/go-genesys/contracts"
)

// Event is a scheduled task.
type Event struct {
	spec        *cronSpec
	expr        string
	description string
	run         func() error

	overlapping bool // allow overlapping runs (default: prevented)
	running     sync.Mutex
	err         error // what is wrong with the schedule; see Err

	// Constraints, all checked when the event comes due.
	location     *time.Location
	filters      []func() bool
	rejects      []func() bool
	timeFilters  []func(time.Time) bool
	environments []string
	environment  string

	// Hooks.
	beforeHooks  []func()
	afterHooks   []func(error)
	successHooks []func()
	failureHooks []func(error)

	// Exec output and single-instance coordination.
	mu          sync.Mutex
	lastOutput  string
	outputPath  string
	onOneServer bool
	cache       cache.Store
}

// Schedule holds the application's scheduled events.
type Schedule struct {
	events      []*Event
	environment string
	cache       cache.Store
	app         contracts.Application
	mu          sync.Mutex
}

// SetApp gives the schedule the application it runs in, for tasks that
// need its services. The ScheduleServiceProvider calls this.
func (s *Schedule) SetApp(app contracts.Application) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.app = app
}

// App returns the application the schedule runs in - nil for a schedule
// built with New outside one. A task resolves what it needs from it when
// it runs, typed configuration included:
//
//	WithSchedule(func(s *schedule.Schedule) {
//	    s.Call(func() error {
//	        settings := container.MustResolve[*settings.Billing](s.App())
//	        return billing.Charge(settings.Gateway)
//	    }).Daily()
//	})
//
// The schedule is defined while providers register, before they boot:
// resolve services inside the task, not around it.
func (s *Schedule) App() contracts.Application {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.app
}

// Err reports every task whose schedule is invalid - a cron expression
// that does not parse, a time of day that does not exist, an unknown
// timezone, a task with nothing to run - naming each task. Such a task
// could never run, so the ScheduleServiceProvider refuses to boot the
// application while Err is not nil.
func (s *Schedule) Err() error {
	var problems []error
	for i, event := range s.Events() {
		if err := event.Err(); err != nil {
			problems = append(problems, fmt.Errorf("scheduled task %s: %w", event.name(i+1), err))
		}
	}
	return errors.Join(problems...)
}

// name identifies the event in an error: its description, or its
// position in the schedule.
func (e *Event) name(position int) string {
	if e.description != "" {
		return fmt.Sprintf("%q", e.description)
	}
	return fmt.Sprintf("#%d", position)
}

// New creates an empty schedule.
func New() *Schedule {
	return &Schedule{}
}

// Call schedules a function. Chain frequency methods to set when it runs:
//
//	schedule.Call(cleanup).Daily()
//	schedule.Call(report).Cron("0 8 * * 1-5")
func (s *Schedule) Call(fn func() error) *Event {
	event := &Event{run: fn}
	event.Cron("* * * * *")

	s.mu.Lock()
	event.environment = s.environment
	event.cache = s.cache
	s.events = append(s.events, event)
	s.mu.Unlock()

	return event
}

// Events returns all scheduled events.
func (s *Schedule) Events() []*Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]*Event(nil), s.events...)
}

// Description labels the event for logs and schedule listings.
func (e *Event) Description(text string) *Event {
	e.description = text
	return e
}

// GetDescription returns the event's label.
func (e *Event) GetDescription() string {
	return e.description
}

// Expression returns the event's cron expression.
func (e *Event) Expression() string {
	return e.expr
}

// Err reports what is wrong with the event's schedule, or nil. An event
// with an error is never due, and Run returns the error.
func (e *Event) Err() error {
	if e.err != nil {
		return e.err
	}
	if e.run == nil {
		return errors.New("schedule: the task has nothing to run")
	}
	return nil
}

// fail records a problem with the event's schedule. Problems accumulate:
// a later valid call does not hide an earlier invalid one.
func (e *Event) fail(err error) {
	e.err = errors.Join(e.err, err)
}

// Cron schedules the event with a raw 5-field cron expression.
func (e *Event) Cron(expr string) *Event {
	spec, err := parseCron(expr)
	if err != nil {
		e.fail(err)
		// Not the previous expression: a listing would show that as the
		// schedule.
		e.spec = nil
		e.expr = expr
		return e
	}
	e.spec = spec
	e.expr = expr
	return e
}

// EveryMinute runs the event every minute.
func (e *Event) EveryMinute() *Event { return e.Cron("* * * * *") }

// EveryFiveMinutes runs the event every five minutes.
func (e *Event) EveryFiveMinutes() *Event { return e.Cron("*/5 * * * *") }

// EveryTenMinutes runs the event every ten minutes.
func (e *Event) EveryTenMinutes() *Event { return e.Cron("*/10 * * * *") }

// EveryThirtyMinutes runs the event every thirty minutes.
func (e *Event) EveryThirtyMinutes() *Event { return e.Cron("*/30 * * * *") }

// Hourly runs the event at the top of every hour.
func (e *Event) Hourly() *Event { return e.Cron("0 * * * *") }

// HourlyAt runs the event at the given minute of every hour.
func (e *Event) HourlyAt(minute int) *Event {
	return e.Cron(fmt.Sprintf("%d * * * *", minute))
}

// Daily runs the event at midnight.
func (e *Event) Daily() *Event { return e.Cron("0 0 * * *") }

// DailyAt runs the event daily at the given "15:04" time.
func (e *Event) DailyAt(at string) *Event {
	t, err := time.Parse("15:04", at)
	if err != nil {
		e.fail(fmt.Errorf("schedule: DailyAt expects HH:MM, got %q", at))
		e.spec = nil
		return e
	}
	return e.Cron(fmt.Sprintf("%d %d * * *", t.Minute(), t.Hour()))
}

// Weekly runs the event on Sundays at midnight.
func (e *Event) Weekly() *Event { return e.Cron("0 0 * * 0") }

// WeeklyOn runs the event weekly on the given day (0 = Sunday) and time.
func (e *Event) WeeklyOn(day int, at string) *Event {
	t, err := time.Parse("15:04", at)
	if err != nil {
		e.fail(fmt.Errorf("schedule: WeeklyOn expects HH:MM, got %q", at))
		e.spec = nil
		return e
	}
	return e.Cron(fmt.Sprintf("%d %d * * %d", t.Minute(), t.Hour(), day))
}

// Monthly runs the event on the first of the month at midnight.
func (e *Event) Monthly() *Event { return e.Cron("0 0 1 * *") }

// AllowOverlapping lets a run start even when the previous run has not
// finished (prevented by default).
func (e *Event) AllowOverlapping() *Event {
	e.overlapping = true
	return e
}

// IsDue reports whether the event should run at the given time, taking
// its timezone and every constraint into account.
func (e *Event) IsDue(t time.Time) bool {
	if e.err != nil || e.spec == nil {
		return false
	}

	if e.location != nil {
		t = t.In(e.location)
	}

	if !e.spec.matches(t) {
		return false
	}

	for _, within := range e.timeFilters {
		if !within(t) {
			return false
		}
	}
	for _, allow := range e.filters {
		if !allow() {
			return false
		}
	}
	for _, reject := range e.rejects {
		if reject() {
			return false
		}
	}

	if len(e.environments) > 0 && !slices.Contains(e.environments, e.environment) {
		return false
	}

	return true
}

// Run executes the event, honouring overlap prevention, single-instance
// coordination, and the before/after hooks.
func (e *Event) Run() error {
	if e.err != nil {
		return e.err
	}
	if e.run == nil {
		return fmt.Errorf("schedule: event %q has nothing to run", e.label())
	}

	if !e.overlapping {
		if !e.running.TryLock() {
			return nil // previous run still in progress
		}
		defer e.running.Unlock()
	}

	// When several instances share this schedule, only the one that takes
	// the lock runs this firing; the others treat it as not their turn,
	// not a failure. The lock is not released here - see oneServerLockTTL.
	if lock := e.oneServerLock(); lock != nil {
		acquired, err := lock.Get()
		if err != nil {
			return fmt.Errorf("schedule: acquiring the single-instance lock: %w", err)
		}
		if !acquired {
			return nil
		}
	}

	for _, hook := range e.beforeHooks {
		hook()
	}

	err := safeRun(e.run)

	for _, hook := range e.afterHooks {
		hook(err)
	}
	if err != nil {
		for _, hook := range e.failureHooks {
			hook(err)
		}
		return err
	}
	for _, hook := range e.successHooks {
		hook()
	}
	return nil
}

func safeRun(fn func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("schedule: task panicked: %v", r)
		}
	}()
	return fn()
}

// RunDue runs every event due at the given time, collecting errors keyed
// by description (or cron expression).
func (s *Schedule) RunDue(t time.Time) map[string]error {
	results := make(map[string]error)
	var wg sync.WaitGroup
	var mu sync.Mutex

	for _, event := range s.Events() {
		if !event.IsDue(t) {
			continue
		}
		wg.Add(1)
		go func(e *Event) {
			defer wg.Done()
			err := e.Run()
			mu.Lock()
			results[e.label()] = err
			mu.Unlock()
		}(event)
	}
	wg.Wait()
	return results
}

func (e *Event) label() string {
	if e.description != "" {
		return e.description
	}
	return e.expr
}

// Work runs the schedule until the context is cancelled, evaluating due
// events at the top of every minute. Each minute's batch runs in its
// own goroutine so a slow task cannot make the loop skip the following
// minutes (like Laravel's schedule:work, tasks from consecutive minutes
// may overlap); onResult must therefore be safe for concurrent calls.
func (s *Schedule) Work(ctx context.Context, onResult func(label string, err error)) error {
	for {
		// The application's clock, so a test that freezes it decides
		// which minute is evaluated. A frozen clock makes every tick the
		// same minute, a wait of under a minute apart: never a spin.
		now := clock.Now()
		next := now.Truncate(time.Minute).Add(time.Minute)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(next.Sub(now)):
		}

		go func(tick time.Time) {
			for label, err := range s.RunDue(tick) {
				if onResult != nil {
					onResult(label, err)
				}
			}
		}(next)
	}
}
