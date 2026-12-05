package commands

import (
	"fmt"
	"net"
	"time"

	"github.com/genesysflow/go-genesys/contracts"
	"github.com/genesysflow/go-genesys/env"
	"github.com/genesysflow/go-genesys/providers"
	"github.com/genesysflow/go-genesys/telemetry"
	"github.com/spf13/cobra"
)

// defaultPort is where serve listens when neither --port nor PORT says
// otherwise.
const defaultPort = "3000"

// ServeCommand creates the serve command.
//
// The port defaults to the PORT environment variable - which the
// scaffolded .env sets - and to 3000 without one; --port overrides both.
func ServeCommand(app contracts.Application) *cobra.Command {
	var port string
	var host string

	cmd := &cobra.Command{
		Use:         "serve",
		Annotations: map[string]string{telemetry.Untraced: "true"},
		Short:       "Run the development server",
		Long:        `Start the development server for your application.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			// The flags parsed; a failure from here on is the
			// application's, and the usage text would bury it.
			cmd.SilenceUsage = true
			return runServer(app, host, port)
		},
	}

	cmd.Flags().StringVarP(&port, "port", "p", env.Get("PORT", defaultPort), "Port to run the server on ($PORT when set)")
	cmd.Flags().StringVarP(&host, "host", "H", "localhost", "Host to bind the server to")

	return cmd
}

func runServer(app contracts.Application, host, port string) error {
	// The kernel is built the one way route:list and the test helpers
	// build it. A route file that fails - a template naming a route that
	// does not exist, an unknown middleware alias, a panic - stops the
	// server here rather than letting it start with routes missing.
	kernel, err := providers.HTTPKernel(app)
	if err != nil {
		return fmt.Errorf("serve: the server was not started: %w", err)
	}

	logger := app.GetLogger()
	addr := net.JoinHostPort(host, port)
	logger.Info("Starting server", "host", host, "port", port)
	fmt.Printf("Server starting at http://%s\n", addr)

	return kernel.RunWithGracefulShutdown(addr, 10*time.Second)
}
