package commands_test

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/genesysflow/go-genesys/console/commands"
	"github.com/genesysflow/go-genesys/database"
	"github.com/genesysflow/go-genesys/database/migrations"
	"github.com/genesysflow/go-genesys/foundation"
	"github.com/genesysflow/go-genesys/providers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// migrate dumps the schema into database/schema under the application
// root, even when the project has no such directory yet - as every
// project `genesys new` made before it shipped one.
func TestMigrateCreatesTheSchemaDirectory(t *testing.T) {
	base := t.TempDir()
	app := foundation.New(base)
	require.NoError(t, app.Register(&providers.DatabaseServiceProvider{
		Config: &database.Config{
			Default: "test",
			Connections: map[string]database.ConnectionConfig{
				"test": {Driver: "sqlite", Database: filepath.Join(base, "database.sqlite")},
			},
		},
	}))
	require.NoError(t, app.Register(&providers.MigrationServiceProvider{
		Migrations: []migrations.Migration{&createUsers{}},
	}))
	require.NoError(t, app.Boot())

	out, err := captureStdout(t, func() error {
		_, err := runCobra(t, commands.MigrateCommand(app))
		return err
	})
	require.NoError(t, err)
	assert.Contains(t, out, "Migrated:")
	assert.NotContains(t, out, "failed to dump schema")
	assert.FileExists(t, filepath.Join(base, "database", "schema", "schema.sql"))
}

// captureStdout runs fn with os.Stdout redirected, for commands that
// print with fmt.Print.
func captureStdout(t *testing.T, fn func() error) (string, error) {
	t.Helper()
	reader, writer, err := os.Pipe()
	require.NoError(t, err)
	original := os.Stdout
	os.Stdout = writer
	done := make(chan string)
	go func() {
		content, _ := io.ReadAll(reader)
		done <- string(content)
	}()
	runErr := fn()
	os.Stdout = original
	require.NoError(t, writer.Close())
	return <-done, runErr
}
