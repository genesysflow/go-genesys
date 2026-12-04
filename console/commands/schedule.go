package commands

import (
	"context"
	"fmt"
	"os/signal"
	"strings"
	"syscall"

	"github.com/genesysflow/go-genesys/clock"
	"github.com/genesysflow/go-genesys/container"
	"github.com/genesysflow/go-genesys/contracts"
	"github.com/genesysflow/go-genesys/schedule"
	"github.com/genesysflow/go-genesys/telemetry"
	"github.com/spf13/cobra"
)

func resolveSchedule(app contracts.Application) (*schedule.Schedule, error) {
	if err := app.Boot(); err != nil {
		return nil, fmt.Errorf("failed to boot application: %w", err)
	}
	scheduler, err := container.Resolve[*schedule.Schedule](app)
	if err != nil {
		return nil, fmt.Errorf("scheduler not available - register the ScheduleServiceProvider: %w", err)
	}
	return scheduler, nil
}

// ScheduleRunCommand creates the schedule:run command (run due tasks once;
// call it from system cron every minute).
func ScheduleRunCommand(app contracts.Application) *cobra.Command {
	return &cobra.Command{
		Use:   "schedule:run",
		Short: "Run scheduled tasks that are due now",
		RunE: func(cmd *cobra.Command, args []string) error {
			scheduler, err := resolveSchedule(app)
			if err != nil {
				return err
			}
			// A task that can never be due is not "not due".
			if err := scheduler.Err(); err != nil {
				return err
			}

			out := cmd.OutOrStdout()
			results := scheduler.RunDue(clock.Now())
			if len(results) == 0 {
				fmt.Fprintln(out, "No scheduled tasks are due.")
				return nil
			}
			for label, err := range results {
				if err != nil {
					fmt.Fprintf(out, "FAIL %s: %v\n", label, err)
				} else {
					fmt.Fprintf(out, "OK   %s\n", label)
				}
			}
			return nil
		},
	}
}

// ScheduleWorkCommand creates the schedule:work command (long-running
// scheduler loop).
func ScheduleWorkCommand(app contracts.Application) *cobra.Command {
	return &cobra.Command{
		Use:         "schedule:work",
		Annotations: map[string]string{telemetry.Untraced: "true"},
		Short:       "Run the scheduler in the foreground, evaluating every minute",
		RunE: func(cmd *cobra.Command, args []string) error {
			scheduler, err := resolveSchedule(app)
			if err != nil {
				return err
			}
			if err := scheduler.Err(); err != nil {
				return err
			}

			ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()

			fmt.Println("Schedule worker started. Press Ctrl+C to stop.")
			err = scheduler.Work(ctx, func(label string, err error) {
				if err != nil {
					fmt.Printf("FAIL %s: %v\n", label, err)
				} else {
					fmt.Printf("OK   %s\n", label)
				}
			})
			if err != nil && err != context.Canceled {
				return err
			}
			fmt.Println("Schedule worker stopped.")
			return nil
		},
	}
}

// ScheduleListCommand creates the schedule:list command.
func ScheduleListCommand(app contracts.Application) *cobra.Command {
	return &cobra.Command{
		Use:   "schedule:list",
		Short: "List all scheduled tasks",
		RunE: func(cmd *cobra.Command, args []string) error {
			scheduler, err := resolveSchedule(app)
			if err != nil {
				return err
			}

			out := cmd.OutOrStdout()
			events := scheduler.Events()
			if len(events) == 0 {
				fmt.Fprintln(out, "No scheduled tasks defined.")
				return nil
			}
			for _, event := range events {
				description := event.GetDescription()
				if description == "" {
					description = "(no description)"
				}
				fmt.Fprintf(out, "%-20s %s\n", event.Expression(), description)
				if err := event.Err(); err != nil {
					// Every problem, not only the first: errors.Join puts
					// one per line.
					for _, line := range strings.Split(err.Error(), "\n") {
						fmt.Fprintf(out, "%-20s   INVALID: %s\n", "", line)
					}
				}
			}
			return nil
		},
	}
}

// scheduleTaskNotFound is schedule:test's answer to a name no task has:
// the names it does know, so a typo is one look away from fixed.
func scheduleTaskNotFound(scheduler *schedule.Schedule, wanted string) error {
	var known []string
	for _, event := range scheduler.Events() {
		if description := event.GetDescription(); description != "" {
			known = append(known, fmt.Sprintf("%q", description))
		}
	}
	if len(known) == 0 {
		return fmt.Errorf("schedule:test: no scheduled task described as %q; no task has a description - give one with .Description(...)", wanted)
	}
	return fmt.Errorf("schedule:test: no scheduled task described as %q; the scheduled tasks are %s", wanted, strings.Join(known, ", "))
}
