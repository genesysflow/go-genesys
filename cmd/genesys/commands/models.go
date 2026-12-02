package commands

import (
	"errors"
	"fmt"
	"path/filepath"

	"github.com/genesysflow/go-genesys/database/modelgen"
	"github.com/spf13/cobra"
)

// ModelsCmd creates the 'models' command, which writes the table
// descriptors for a package of models.
func ModelsCmd() *cobra.Command {
	var check bool

	cmd := &cobra.Command{
		Use:   "models [dir]",
		Short: "Generate typed table descriptors for your models",
		Long: `Write ` + modelgen.FileName + ` beside your models: for each model, a variable
naming its columns and relations as fields, so queries say

  models.Posts.Query().Where(models.Posts.Slug, slug).With(models.Posts.Author)

and a renamed or removed field is a compile error wherever it was used.

The directory defaults to app/models. Run it after changing a model -
make:model runs it for you - or add to the models package:

  //go:generate genesys models .

With --check nothing is written: the command fails when the descriptors
are out of date, for CI.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dir := "app/models"
			if len(args) > 0 {
				dir = args[0]
			}

			if check {
				if err := modelgen.Check(dir); err != nil {
					if errors.Is(err, modelgen.ErrStale) {
						cmd.SilenceUsage = true
					}
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s is up to date\n", modelgen.FileName)
				return nil
			}

			cmd.SilenceUsage = true
			if err := modelgen.Write(dir); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Wrote %s\n", filepath.Join(dir, modelgen.FileName))
			return nil
		},
	}
	cmd.Flags().BoolVar(&check, "check", false, "fail if the descriptors are out of date, writing nothing")
	return cmd
}
