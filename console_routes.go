package genesys

import (
	"fmt"
	"slices"

	"github.com/genesysflow/go-genesys/contracts"
	"github.com/genesysflow/go-genesys/providers"
	"github.com/spf13/cobra"
)

// routedFrameworkCommands are the framework's commands that run the
// application's own code - jobs, scheduled tasks, seeders - which may
// render a view or build a URL: a mail with a {{route}} link, say. They
// get the route table before they run, as the application's own
// commands do.
var routedFrameworkCommands = []string{
	"queue:work",
	"schedule:run",
	"schedule:work",
	"schedule:test",
	"db:seed",
}

// bindRouterForCommands makes the routes - the "router" {{route}}, the
// route facade and URLFor resolve against - available to every command
// that may render a view or build a URL without serving: the
// application's own commands, and the framework's that run its code.
//
// The kernel is built just before such a command runs: after Boot, and
// outside the application's lock, which providers.HTTPKernel needs. A
// route file that fails stops the command, as it stops `serve`. Commands
// that never run application code - key:generate, migrate, the
// generators - do not run the route files, so a broken route file never
// stands between a developer and the command that would fix it.
func bindRouterForCommands(app contracts.Application, root *cobra.Command, framework []*cobra.Command) {
	for _, cmd := range root.Commands() {
		if !slices.Contains(framework, cmd) || slices.Contains(routedFrameworkCommands, cmd.Name()) {
			bindRouterBeforeRun(app, cmd)
		}
	}
}

// bindRouterBeforeRun builds the HTTP kernel before cmd, and each of its
// subcommands, runs - ahead of the command's own PreRun.
func bindRouterBeforeRun(app contracts.Application, cmd *cobra.Command) {
	if cmd.Runnable() {
		preRunE, preRun := cmd.PreRunE, cmd.PreRun
		cmd.PreRun = nil
		cmd.PreRunE = func(c *cobra.Command, args []string) error {
			if _, err := providers.HTTPKernel(app); err != nil {
				return fmt.Errorf("%s: the routes failed to register: %w", c.Name(), err)
			}
			if preRunE != nil {
				return preRunE(c, args)
			}
			if preRun != nil {
				preRun(c, args)
			}
			return nil
		}
	}
	for _, child := range cmd.Commands() {
		bindRouterBeforeRun(app, child)
	}
}
