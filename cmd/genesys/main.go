// Package main provides the genesys CLI tool.
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/genesysflow/go-genesys/cmd/genesys/commands"
	consolecommands "github.com/genesysflow/go-genesys/console/commands"
	"github.com/genesysflow/go-genesys/foundation"
	"github.com/spf13/cobra"
)

func main() {
	rootCmd := &cobra.Command{
		Use:   "genesys",
		Short: "Go-Genesys CLI - A Laravel-inspired Go web framework",
		Long: `Go-Genesys CLI provides tools for creating and managing
Go web applications using the Go-Genesys framework.

Inspired by Laravel's elegant syntax and powerful features.`,
		Version: foundation.Version,
		// main prints the error once; cobra printing it as well says
		// everything twice.
		SilenceErrors: true,
	}

	// Add commands
	rootCmd.AddCommand(commands.NewCmd())
	rootCmd.AddCommand(commands.UpgradeCmd())
	rootCmd.AddCommand(commands.ModelsCmd())
	rootCmd.AddCommand(commands.VetCmd())

	// The generators, run against the project around the working
	// directory without building it: `genesys make:migration` works while
	// the application does not compile, which `go run . make:migration`
	// cannot. key:generate needs no application either, and here it runs
	// without booting one.
	rootCmd.AddCommand(consolecommands.Generators(consolecommands.ProjectRoot)...)
	rootCmd.AddCommand(keyGenerateCommand())

	if err := rootCmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// keyGenerateCommand is key:generate writing the project's .env - the
// one beside go.mod - from anywhere inside the project, as the
// generators do, unless --env names another file. Outside a project it
// writes ./.env, as before.
func keyGenerateCommand() *cobra.Command {
	cmd := consolecommands.KeyGenerateCommand(nil)
	cmd.PreRunE = func(cmd *cobra.Command, args []string) error {
		if cmd.Flags().Changed("env") {
			return nil
		}
		root, err := consolecommands.ProjectRoot()
		if err != nil {
			// Outside a project: the .env in the working directory.
			return nil
		}
		return cmd.Flags().Set("env", filepath.Join(root, ".env"))
	}
	return cmd
}
