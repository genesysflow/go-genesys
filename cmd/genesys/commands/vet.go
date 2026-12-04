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
		Short: "Find route, view, relation, column and config names that name nothing",
		Long: `Check the names a Genesys application spells as strings against what
they name, before a request follows them:

  route      RedirectToRoute, URLFor and friends name a declared route
  view       ctx.View and friends name a template under the views directory
  relation   With, WhereHas, Load and WithCount name a model's relation
  column     Where, OrderBy and friends name a model's column
  config     GetString and friends, Section and Bind name a key in config/
  authorize  auth.Authorize binds a {param} its route declares

Only what can be proved is reported: a name built at run time, a model
that is a type parameter, a router whose prefix is out of sight is left
alone. Silence a finding with //genesys:vet-ignore on its line or the
line before.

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
