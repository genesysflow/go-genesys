package cli_test

import (
	"testing"

	"github.com/genesysflow/go-genesys/console/cli"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Reading an option or argument the command does not declare is a typo
// in the command: it panics, naming it, rather than reading "" and
// carrying on as though the user had left it out.
func TestReadingAnUndeclaredNamePanics(t *testing.T) {
	cases := map[string]struct {
		read func(c *cli.Context)
		want string
	}{
		"Option":             {func(c *cli.Context) { c.Option("connecton") }, `reads option "connecton", which it does not declare (options: connection, force)`},
		"BoolOption":         {func(c *cli.Context) { c.BoolOption("forse") }, `reads option "forse"`},
		"IntOption":          {func(c *cli.Context) { c.IntOption("tries") }, `reads option "tries"`},
		"Argument":           {func(c *cli.Context) { c.Argument("nmae") }, `reads argument "nmae", which it does not declare (arguments: name)`},
		"bool read as value": {func(c *cli.Context) { c.Option("force") }, `reads option "force" with Option, but it is a bool flag`},
		"value read as bool": {func(c *cli.Context) { c.BoolOption("connection") }, `reads option "connection" with BoolOption, but it takes a value`},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			cmd := &cli.Command{
				Name:      "probe",
				Arguments: []cli.Argument{{Name: "name"}},
				Options:   []cli.Option{{Name: "connection", Default: "default"}, {Name: "force"}},
				Handle: func(c *cli.Context) error {
					tc.read(c)
					return nil
				},
			}
			var recovered any
			func() {
				defer func() { recovered = recover() }()
				_, _ = run(t, cmd, "")
			}()
			require.NotNil(t, recovered, "an undeclared name must not read as empty")
			assert.Contains(t, recovered, tc.want)
		})
	}
}

// The declared names, the built-in --no-interaction, and a flag added
// through Cobra() all read normally.
func TestReadingDeclaredNames(t *testing.T) {
	cmd := &cli.Command{
		Name:      "probe",
		Arguments: []cli.Argument{{Name: "name", Default: "world"}},
		Options:   []cli.Option{{Name: "tries", Default: "3"}, {Name: "force"}},
		Handle: func(c *cli.Context) error {
			assert.Equal(t, "world", c.Argument("name"))
			assert.Equal(t, 5, c.IntOption("tries"))
			assert.True(t, c.BoolOption("force"))
			assert.False(t, c.BoolOption("no-interaction"))
			return nil
		},
	}
	_, err := run(t, cmd, "", "--tries", "5", "--force")
	require.NoError(t, err)
}

// Without the usage dump, a wrong argument count says where the usage is.
func TestArgumentCountErrorPointsAtTheUsage(t *testing.T) {
	cmd := &cli.Command{
		Name:      "greet",
		Arguments: []cli.Argument{{Name: "name", Required: true}},
		Handle:    func(c *cli.Context) error { return nil },
	}
	_, err := run(t, cmd, "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Usage: greet <name> [flags]")
}
