package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/genesysflow/go-genesys/container"
	"github.com/genesysflow/go-genesys/database"
	"github.com/genesysflow/go-genesys/database/migrations"
	"github.com/genesysflow/go-genesys/database/schema"
	"github.com/genesysflow/go-genesys/example/bootstrap"
)

// The committed database/schema/schema.sql is what `migrate` dumps from
// the example's migrations. It once drifted - hand-written, with quoted
// identifiers the dumper never writes - so a reader comparing it with
// their own dump saw a diff that meant nothing. After changing a
// migration, run `go run . migrate` here to regenerate it.
func TestCommittedSchemaIsMigratesOwnDump(t *testing.T) {
	t.Setenv("DB_DATABASE", filepath.Join(t.TempDir(), "schema.sqlite"))

	app := bootstrap.App()
	if err := app.Boot(); err != nil {
		t.Fatalf("boot: %v", err)
	}
	t.Cleanup(func() { _ = app.Terminate() })

	migrator := container.MustResolve[*migrations.Migrator](app)
	if _, err := migrator.Run(); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	conn := container.MustResolve[*database.Manager](app).Connection()
	fresh := filepath.Join(t.TempDir(), "schema.sql")
	if err := schema.NewDumper(conn.DB(), conn.Driver()).Dump(fresh); err != nil {
		t.Fatalf("dump: %v", err)
	}

	want, err := os.ReadFile(fresh)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join("database", "schema", "schema.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Errorf("database/schema/schema.sql is not what migrate dumps - run `go run . migrate` in example/ to regenerate it.\ncommitted:\n%s\nmigrate dumps:\n%s", got, want)
	}
}
