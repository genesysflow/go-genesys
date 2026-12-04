package providers

import (
	"github.com/genesysflow/go-genesys/cache"
	"github.com/genesysflow/go-genesys/container"
	"github.com/genesysflow/go-genesys/contracts"
	"github.com/genesysflow/go-genesys/schedule"
)

// ScheduleServiceProvider registers the task scheduler.
//
//	app.Register(&providers.ScheduleServiceProvider{
//	    Define: func(s *schedule.Schedule) {
//	        s.Call(pruneSessions).Daily().Description("prune sessions")
//	    },
//	})
type ScheduleServiceProvider struct {
	BaseProvider

	// Define registers the application's scheduled tasks.
	Define func(*schedule.Schedule)

	scheduler *schedule.Schedule
}

// Register registers the scheduler.
func (p *ScheduleServiceProvider) Register(app contracts.Application) error {
	p.app = app

	scheduler := schedule.New()
	scheduler.SetApp(app)

	// Events constrained with Environments() need to know where they are
	// running. The store OnOneServer() coordinates through is given at
	// Boot, once the cache provider has configured it.
	scheduler.SetEnvironment(app.Environment())

	if p.Define != nil {
		p.Define(scheduler)
	}
	app.InstanceType(scheduler)
	app.BindValue("schedule", scheduler)
	p.scheduler = scheduler

	return nil
}

// Boot refuses a schedule with a task that could never run - an invalid
// cron expression or time of day, an unknown timezone - naming each one,
// rather than leave the task silently never due.
func (p *ScheduleServiceProvider) Boot(app contracts.Application) error {
	if p.scheduler == nil {
		return nil
	}
	// Resolved here, not in Register: there the cache provider had not
	// configured its stores yet, so the default store was built as an
	// unconfigured memory store - one that coordinates nothing across
	// servers, and that then stood in for the configured default.
	if manager, err := container.Resolve[*cache.Manager](app); err == nil {
		if store, err := manager.Store(); err == nil {
			p.scheduler.UseCache(store)
		}
	}
	return p.scheduler.Err()
}

// Provides returns the services this provider registers.
func (p *ScheduleServiceProvider) Provides() []string {
	return []string{
		"schedule",
	}
}
