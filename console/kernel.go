package console

import (
	"context"
	"os"
	"time"

	"github.com/genesysflow/go-genesys/container"
	"github.com/genesysflow/go-genesys/contracts"
	"github.com/genesysflow/go-genesys/telemetry"
	"github.com/spf13/cobra"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// Kernel is the console kernel that handles CLI commands.
type Kernel struct {
	app     contracts.Application
	rootCmd *cobra.Command
}

// KernelConfig defines configuration for the console kernel.
type KernelConfig struct {
	// Name is the application name used in the CLI.
	Name string

	// Short is a short description of the application.
	Short string

	// Long is a long description of the application.
	Long string
}

// DefaultKernelConfig returns the default kernel configuration.
func DefaultKernelConfig() KernelConfig {
	return KernelConfig{
		Name:  "app",
		Short: "Application CLI",
		Long:  "A web application built with the Go-Genesys framework.",
	}
}

// NewKernel creates a new console kernel.
func NewKernel(app contracts.Application, config ...KernelConfig) *Kernel {
	cfg := DefaultKernelConfig()
	if len(config) > 0 {
		cfg = config[0]
	}

	rootCmd := &cobra.Command{
		Use:   cfg.Name,
		Short: cfg.Short,
		Long:  cfg.Long,
	}

	return &Kernel{
		app:     app,
		rootCmd: rootCmd,
	}
}

// Run executes the console application with os.Args.
func (k *Kernel) Run() error {
	return k.execute(os.Args[1:])
}

// Handle executes the console application with provided arguments.
func (k *Kernel) Handle(args []string) error {
	k.rootCmd.SetArgs(args)
	return k.execute(args)
}

// execute runs the command args name, in a span of its own when the
// application is traced (see genesys.Configure().WithTracing). The
// command reads the span's context from cmd.Context().
func (k *Kernel) execute(args []string) error {
	provider, _ := container.Resolve[trace.TracerProvider](k.app)
	if provider == nil {
		return k.rootCmd.Execute()
	}
	// The process ends when the command returns, so whatever spans the
	// provider is still holding - the command's, a worker's last jobs -
	// are sent first.
	defer flush(provider)

	cmd, _, err := k.rootCmd.Find(args)
	if err != nil || cmd == nil || cmd == k.rootCmd || cmd.Annotations[telemetry.Untraced] != "" {
		return k.rootCmd.Execute()
	}

	// Keep a context the caller gave the command, or the root - a
	// deadline, values.
	root := k.rootCmd.Context()
	if root == nil {
		root = context.Background()
	}
	base := cmd.Context()
	if base == nil {
		base = root
	}
	ctx, span := telemetry.StartRoot(base, provider, "console "+cmd.Name(), trace.SpanKindInternal,
		attribute.String("genesys.command", cmd.CommandPath()))
	// Cobra hands a subcommand the root's context only while its own is
	// unset, so set it for this run, and unset it after.
	// ExecuteContext replaces the root's context too: put both back, so
	// the next run does not start under this run's ended span.
	previous := cmd.Context()
	cmd.SetContext(ctx)
	err = k.rootCmd.ExecuteContext(ctx)
	cmd.SetContext(previous)
	k.rootCmd.SetContext(root)
	telemetry.End(span, err)
	return err
}

// flush sends the spans a provider has batched, for one that batches.
func flush(provider trace.TracerProvider) {
	flusher, ok := provider.(interface{ ForceFlush(context.Context) error })
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = flusher.ForceFlush(ctx)
}

// RootCommand returns the underlying cobra root command.
func (k *Kernel) RootCommand() *cobra.Command {
	return k.rootCmd
}

// App returns the application instance for resolving dependencies.
func (k *Kernel) App() contracts.Application {
	return k.app
}

// AddCommand adds a command to the root command.
func (k *Kernel) AddCommand(cmds ...*cobra.Command) {
	k.rootCmd.AddCommand(cmds...)
}
