package commands

import (
	"errors"
	"fmt"
	"os"

	"github.com/genesysflow/go-genesys/cmd/genesys/internal/vet"
	"github.com/spf13/cobra"
)

// errFindings makes the command exit non-zero without repeating what it
// already printed.
var errFindings = errors.New("")

// VetCmd creates the 'vet' command.
func VetCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "vet [packages]",
		Short: "Find route, view, relation, column, config and other names that name nothing",
		Long: `Check the names a Genesys application spells as strings against what
they name, before a request follows them:

  route      RedirectToRoute, URLFor, URL and route.URL name a declared
             route, and no route name is declared twice in one function
  param      the params a URL call passes fill the route's {params};
             BindModel binds a {param} a route of its handler declares
  view       ctx.View and friends, {{template}}, {{component}} and the
             layout in config/view.yaml name a template that exists
  relation   With, WhereHas, Load and WithCount name a model's relation;
             rel tags join on columns the models have
  column     Where, OrderBy and friends name a model's column - on a
             model query, db.Table on a model's table, a WhereHas
             callback, BindModelBy and auth.Authorize's column
  config     GetString and friends (and the facade's), {{config}},
             Section and Bind name a key in config/; config tags match
             the keys a section's file sets
  authorize  auth.Authorize, inline or in a helper, binds a {param} its
             route declares
  schedule   Cron, DailyAt, WeeklyOn, Between and Timezone literals parse
  event      Listen names an event the module declares
  option     c.Option and c.Argument name what the cli.Command declares

Only what can be proved is reported: a name built at run time, a model
that is a type parameter, a router whose prefix is out of sight is left
alone. Silence a finding with //genesys:vet-ignore on its line or the
line before (in a template or YAML file, genesys:vet-ignore anywhere on
the line).

Exits non-zero when anything is found, for CI.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			cmd.SilenceUsage = true
			report, err := vet.Run(".", os.Environ(), args...)
			if err != nil {
				return err
			}

			out := cmd.OutOrStdout()
			for _, note := range report.Skipped {
				fmt.Fprintf(cmd.ErrOrStderr(), "skipped %s\n", note)
			}
			for _, finding := range report.Findings {
				fmt.Fprintln(out, finding)
			}
			if len(report.Findings) > 0 {
				cmd.SilenceErrors = true
				return errFindings
			}
			return nil
		},
	}
}
