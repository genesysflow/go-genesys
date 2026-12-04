package console_test

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/genesysflow/go-genesys/console"
	"github.com/genesysflow/go-genesys/console/cli"
	"github.com/genesysflow/go-genesys/foundation"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A failing command's error is printed once - not "Error: X" and then X
// again - with no usage dump, whether the command is a plain cobra one
// (most of the framework's) or a cli.Command, called directly or through
// another command.
func TestKernelPrintsACommandErrorOnce(t *testing.T) {
	app := foundation.New(t.TempDir())
	kernel := console.NewKernel(app)
	boom := errors.New("the database is unreachable")
	kernel.AddCommand(&cobra.Command{
		Use:  "fails",
		RunE: func(*cobra.Command, []string) error { return boom },
	})
	kernel.AddCommand((&cli.Command{
		Name:   "calls",
		Handle: func(c *cli.Context) error { return c.Call("fails") },
	}).Cobra(app))

	for _, args := range [][]string{{"fails"}, {"calls"}} {
		var out, errOut bytes.Buffer
		kernel.RootCommand().SetOut(&out)
		kernel.RootCommand().SetErr(&errOut)

		err := kernel.Handle(args)
		require.ErrorIs(t, err, boom)

		assert.Equal(t, 1, strings.Count(errOut.String()+out.String(), "the database is unreachable"), args)
		assert.Equal(t, "Error: the database is unreachable\n", errOut.String(), args)
		assert.NotContains(t, out.String(), "Usage:", args)
	}
}

// A mistyped flag still says where the usage is.
func TestKernelPointsAMistypedFlagAtTheUsage(t *testing.T) {
	app := foundation.New(t.TempDir())
	kernel := console.NewKernel(app)
	kernel.AddCommand(&cobra.Command{Use: "work", RunE: func(*cobra.Command, []string) error { return nil }})

	var errOut bytes.Buffer
	kernel.RootCommand().SetErr(&errOut)
	kernel.RootCommand().SetOut(&bytes.Buffer{})
	err := kernel.Handle([]string{"work", "--tires=3"})
	require.Error(t, err)
	assert.Contains(t, errOut.String(), "unknown flag: --tires")
	assert.Contains(t, errOut.String(), "see app work --help")
}

// With no usage dump, a wrong argument count on a plain cobra command -
// most of the framework's - still says where the usage is.
func TestKernelPointsAnArgumentErrorAtTheUsage(t *testing.T) {
	app := foundation.New(t.TempDir())
	kernel := console.NewKernel(app)
	kernel.AddCommand(&cobra.Command{
		Use:  "queue:retry <id|all>",
		Args: cobra.ExactArgs(1),
		RunE: func(*cobra.Command, []string) error { return nil },
	})

	for range 2 { // wrapped once, however often the kernel runs
		var errOut bytes.Buffer
		kernel.RootCommand().SetErr(&errOut)
		kernel.RootCommand().SetOut(&bytes.Buffer{})
		require.Error(t, kernel.Handle([]string{"queue:retry"}))
		assert.Contains(t, errOut.String(), "accepts 1 arg(s), received 0")
		assert.Equal(t, 1, strings.Count(errOut.String(), "Usage: app queue:retry <id|all>"), errOut.String())
	}
}
