package commands

import (
	"fmt"
	"go/format"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/genesysflow/go-genesys/clock"
	"github.com/genesysflow/go-genesys/contracts"
	"github.com/genesysflow/go-genesys/support"
	"github.com/spf13/cobra"
)

// MakeMigrationCommand creates the make:migration command.
func MakeMigrationCommand(app contracts.Application) *cobra.Command {
	return makeMigrationCommand(appRoot(app))
}

func makeMigrationCommand(root projectRoot) *cobra.Command {
	var options migrationOptions
	cmd := &cobra.Command{
		Use:   "make:migration <name>",
		Short: "Create a new database migration",
		Long: `Create a new database migration and add it to WithMigrations in bootstrap/app.go.

The table is read from the name, the way Laravel reads it:

  create_users_table               creates "users"
  add_role_to_users_table          changes "users"   (also _from_ and _in_)

--create and --table name the table outright.`,
		Example: `  make:migration create_posts_table
  make:migration add_slug_to_posts_table
  make:migration backfill_slugs --table=posts`,
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			base, err := root()
			if err != nil {
				return err
			}
			_, err = createMigration(cmd.OutOrStdout(), base, args[0], options)
			return err
		},
	}
	cmd.Flags().StringVar(&options.Create, "create", "", "the table the migration creates")
	cmd.Flags().StringVar(&options.Table, "table", "", "the table the migration changes")
	return cmd
}

// migrationOptions name the table outright, overriding what the
// migration's name suggests.
type migrationOptions struct {
	Create string
	Table  string
}

// Laravel's TableGuesser patterns: the first that matches decides.
var (
	createPatterns = []*regexp.Regexp{
		regexp.MustCompile(`^create_(\w+)_table$`),
		regexp.MustCompile(`^create_(\w+)$`),
	}
	changePatterns = []*regexp.Regexp{
		regexp.MustCompile(`.+_(?:to|from|in)_(\w+)_table$`),
		regexp.MustCompile(`.+_(?:to|from|in)_(\w+)$`),
	}
)

// guessTable reads the table a migration is about from its name:
// create_users_table creates users, add_role_to_users_table changes it.
// A name that says neither leaves both empty.
func guessTable(name string) (create, table string) {
	for _, pattern := range createPatterns {
		if m := pattern.FindStringSubmatch(name); m != nil {
			return m[1], ""
		}
	}
	for _, pattern := range changePatterns {
		if m := pattern.FindStringSubmatch(name); m != nil {
			return "", m[1]
		}
	}
	return "", ""
}

// migrationStamp matches the timestamp prefix of a migration file.
var migrationStamp = regexp.MustCompile(`^(\d{4}_\d{2}_\d{2}_\d{6})_`)

const stampLayout = "2006_01_02_150405"

// nextMigrationStamp is now, or one second past the newest migration
// already in dir, whichever is later. Migrations run in name order, so
// two made in the same second would otherwise run alphabetically - a
// child table's before its parent's.
func nextMigrationStamp(dir string, now time.Time) string {
	stamp := now.Format(stampLayout)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return stamp
	}
	latest := ""
	for _, entry := range entries {
		if m := migrationStamp.FindStringSubmatch(entry.Name()); m != nil && m[1] > latest {
			latest = m[1]
		}
	}
	if latest < stamp {
		return stamp
	}
	last, err := time.Parse(stampLayout, latest)
	if err != nil {
		return stamp
	}
	return last.Add(time.Second).Format(stampLayout)
}

// createMigration writes a migration and registers it in
// bootstrap/app.go, returning the file it wrote.
func createMigration(out io.Writer, basePath, name string, options migrationOptions) (string, error) {
	migrationName := support.ToSnakeCase(name)
	typeName := support.ToPascalCase(migrationName)
	if !identifier.MatchString(migrationName) || !identifier.MatchString(typeName) {
		return "", fmt.Errorf("make:migration: %q is not a usable migration name", name)
	}

	create, table := guessTable(migrationName)
	switch {
	case options.Create != "":
		create, table = options.Create, ""
	case options.Table != "":
		create, table = "", options.Table
	}
	for flag, value := range map[string]string{"create": create, "table": table} {
		if value != "" {
			if err := checkIdentifier(flag, value); err != nil {
				return "", err
			}
		}
	}

	return newMigration(out, basePath, migrationName, "migration.go.tmpl", map[string]string{
		"Create": create,
		"Table":  table,
	})
}

// newMigration renders a migration template under the next free
// timestamp and registers it in bootstrap/app.go, returning the file it
// wrote. The template gets Name, Timestamp and LowerName, and extra.
func newMigration(out io.Writer, basePath, migrationName, templateName string, extra map[string]string) (string, error) {
	typeName := support.ToPascalCase(migrationName)
	dir := filepath.Join(basePath, "database", "migrations")

	// The type is named after the migration, so a second one of the same
	// name would not compile.
	if existing, _ := filepath.Glob(filepath.Join(dir, "*_"+migrationName+".go")); len(existing) > 0 {
		return "", fmt.Errorf("make:migration: a %s migration already exists: %s", migrationName, relativeToBase(basePath, existing[0]))
	}

	timestamp := nextMigrationStamp(dir, clock.Now())
	path := filepath.Join(dir, timestamp+"_"+migrationName+".go")

	data := map[string]string{
		"Name":      typeName,
		"Timestamp": timestamp,
		"LowerName": migrationName,
	}
	for key, value := range extra {
		data[key] = value
	}
	content, err := render(templateName, data)
	if err != nil {
		return "", err
	}
	if err := writeGenerated(path, content); err != nil {
		return "", fmt.Errorf("make:migration: %w", err)
	}
	fmt.Fprintf(out, "✓ Migration created: %s\n", relativeToBase(basePath, path))

	registerMigration(out, basePath, "&m."+typeName+"{}")
	return path, nil
}

// migrationMarker is the line in bootstrap/app.go new migrations are
// added above.
const migrationMarker = "// DO NOT DELETE: Add new migrations here\n"

// registerMigration adds a migration to the WithMigrations list in
// bootstrap/app.go, above the marker comment. Without the marker the
// migration is still written; the developer is told to list it.
func registerMigration(out io.Writer, basePath, entry string) {
	path := filepath.Join(basePath, "bootstrap", "app.go")
	txt, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(txt), migrationMarker) {
		// The migration exists but nothing runs it; saying nothing would
		// leave the developer wondering why migrate never picks it up.
		fmt.Fprintf(out, "! bootstrap/app.go has no %q line, so add %s to the Migrations list yourself\n",
			strings.TrimSpace(migrationMarker), entry)
		return
	}
	updated := []byte(strings.Replace(string(txt), migrationMarker, entry+",\n\t\t\t"+migrationMarker, 1))
	// The list's alignment changes once it has entries; keep the file as
	// gofmt would. Should the file not parse, it is written as edited.
	if formatted, err := format.Source(updated); err == nil {
		updated = formatted
	}
	if err := os.WriteFile(path, updated, 0o644); err != nil {
		fmt.Fprintf(out, "! failed to update bootstrap/app.go (%v): add %s to the Migrations list yourself\n", err, entry)
	}
}
