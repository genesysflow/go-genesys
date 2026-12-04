package commands

import (
	"context"
	"errors"
	"fmt"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/genesysflow/go-genesys/clock"
	"github.com/genesysflow/go-genesys/container"
	"github.com/genesysflow/go-genesys/contracts"
	"github.com/genesysflow/go-genesys/queue"
	"github.com/genesysflow/go-genesys/telemetry"
	"github.com/spf13/cobra"
	"go.opentelemetry.io/otel/trace"
)

func resolveQueueConnection(app contracts.Application, name string) (queue.Queue, error) {
	if err := app.Boot(); err != nil {
		return nil, fmt.Errorf("failed to boot application: %w", err)
	}
	manager, err := container.Resolve[*queue.Manager](app)
	if err != nil {
		return nil, fmt.Errorf("queue manager not available: %w", err)
	}
	return manager.Connection(name)
}

// QueueWorkCommand creates the queue:work command.
func QueueWorkCommand(app contracts.Application) *cobra.Command {
	cmd := &cobra.Command{
		Use:         "queue:work",
		Annotations: map[string]string{telemetry.Untraced: "true"},
		Short:       "Process jobs from the queue",
		RunE: func(cmd *cobra.Command, args []string) error {
			connName, _ := cmd.Flags().GetString("connection")
			queueName, _ := cmd.Flags().GetString("queue")
			sleep, _ := cmd.Flags().GetDuration("sleep")
			tries, _ := cmd.Flags().GetInt("tries")
			once, _ := cmd.Flags().GetBool("once")
			stopWhenEmpty, _ := cmd.Flags().GetBool("stop-when-empty")
			quiet, _ := cmd.Flags().GetBool("quiet")
			out, errOut := cmd.OutOrStdout(), cmd.ErrOrStderr()

			conn, err := resolveQueueConnection(app, connName)
			if err != nil {
				return err
			}
			driver, ok := conn.(queue.Driver)
			if !ok {
				return fmt.Errorf("queue connection does not support workers (the sync driver runs jobs inline)")
			}

			worker := queue.NewWorker(driver)
			if provider, err := container.Resolve[trace.TracerProvider](app); err == nil {
				worker.TracerProvider = provider
			}
			displayQueue := queueName
			if strings.Contains(queueName, ",") {
				for _, entry := range strings.Split(queueName, ",") {
					if trimmed := strings.TrimSpace(entry); trimmed != "" {
						worker.Queues = append(worker.Queues, trimmed)
					}
				}
				queueName = ""
			}
			worker.Queue = queueName
			worker.Sleep = sleep
			worker.Tries = tries
			worker.OnError = func(err error) {
				// A job's own failure is on its line already; with --quiet
				// there is no line, so it is reported here.
				var jobErr *queue.JobError
				if !quiet && errors.As(err, &jobErr) {
					return
				}
				fmt.Fprintf(errOut, "[queue] %v\n", err)
			}
			if !quiet {
				worker.OnJob = func(result queue.JobResult) {
					fmt.Fprintln(out, jobLine(clock.Now(), result))
				}
			}

			if once {
				_, err := worker.RunOnce()
				return err
			}
			if stopWhenEmpty {
				return worker.Drain()
			}

			ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()

			if !quiet {
				fmt.Fprintf(out, "Processing jobs from the [%s] queue. Press Ctrl+C to stop.\n", displayQueueName(displayQueue))
			}
			if err := worker.Run(ctx); err != nil && err != context.Canceled {
				return err
			}
			if !quiet {
				fmt.Fprintln(out, "Worker stopped gracefully.")
			}
			return nil
		},
	}

	cmd.Flags().String("connection", "", "Queue connection to use (default from config)")
	cmd.Flags().String("queue", "", "Queue to process; a comma list (high,default) drains in priority order")
	cmd.Flags().Duration("sleep", time.Second, "Sleep duration when the queue is empty")
	cmd.Flags().Int("tries", 3, "Max attempts per job before it is marked failed")
	cmd.Flags().Bool("once", false, "Process a single job and exit")
	cmd.Flags().Bool("stop-when-empty", false, "Process jobs until the queue is empty, then exit")
	cmd.Flags().BoolP("quiet", "q", false, "Print no line per job; errors are still reported")

	return cmd
}

// jobLine renders one settled job the way queue:work prints it:
//
//	2026-08-17 03:00:00 jobs.PublishPost DONE 12ms
//	2026-08-17 03:00:01 jobs.SendDigest RETRY attempt 1 of 3, again in 5s: smtp timeout
func jobLine(at time.Time, result queue.JobResult) string {
	took := result.Duration.Round(time.Millisecond)
	if took == 0 && result.Duration > 0 {
		took = result.Duration.Round(time.Microsecond)
	}
	var detail string
	switch result.Status {
	case queue.JobDone:
		detail = took.String()
	case queue.JobRetrying:
		detail = fmt.Sprintf("attempt %d of %d, again in %s: %v", result.Attempt, result.Tries, result.RetryIn, result.Err)
	case queue.JobFailed:
		detail = fmt.Sprintf("attempt %d of %d: %v", result.Attempt, result.Tries, result.Err)
	case queue.JobDeferred:
		detail = fmt.Sprintf("another run holds its overlap lock, again in %s (no attempt used)", result.RetryIn)
	}
	return fmt.Sprintf("%s %s %s %s", at.Format("2006-01-02 15:04:05"), result.Name, result.Status, detail)
}

func displayQueueName(name string) string {
	if name == "" {
		return "default"
	}
	return name
}

// QueueFailedCommand creates the queue:failed command.
func QueueFailedCommand(app contracts.Application) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "queue:failed",
		Short: "List failed queue jobs",
		RunE: func(cmd *cobra.Command, args []string) error {
			connName, _ := cmd.Flags().GetString("connection")
			conn, err := resolveQueueConnection(app, connName)
			if err != nil {
				return err
			}
			provider, ok := conn.(queue.FailedJobProvider)
			if !ok {
				return fmt.Errorf("queue connection does not track failed jobs")
			}

			failed, err := provider.ListFailed()
			if err != nil {
				return err
			}
			if len(failed) == 0 {
				fmt.Println("No failed jobs.")
				return nil
			}
			for _, f := range failed {
				fmt.Printf("[%d] %s (queue: %s, failed: %s)\n    %s\n",
					f.ID, f.Name, f.Queue, f.FailedAt.Format(time.RFC3339), f.Exception)
			}
			return nil
		},
	}
	cmd.Flags().String("connection", "", "Queue connection to use")
	return cmd
}

// QueueRetryCommand creates the queue:retry command.
func QueueRetryCommand(app contracts.Application) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "queue:retry <id|all>",
		Short: "Retry failed queue jobs",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			connName, _ := cmd.Flags().GetString("connection")
			conn, err := resolveQueueConnection(app, connName)
			if err != nil {
				return err
			}
			provider, ok := conn.(queue.FailedJobProvider)
			if !ok {
				return fmt.Errorf("queue connection does not track failed jobs")
			}

			if args[0] == "all" {
				failed, err := provider.ListFailed()
				if err != nil {
					return err
				}
				for _, f := range failed {
					if err := provider.RetryFailed(f.ID); err != nil {
						return err
					}
					fmt.Printf("Retried job [%d] %s\n", f.ID, f.Name)
				}
				return nil
			}

			id, err := strconv.ParseInt(args[0], 10, 64)
			if err != nil {
				return fmt.Errorf("invalid job id %q", args[0])
			}
			if err := provider.RetryFailed(id); err != nil {
				return err
			}
			fmt.Printf("Retried job [%d]\n", id)
			return nil
		},
	}
	cmd.Flags().String("connection", "", "Queue connection to use")
	return cmd
}
