package migrations_test

import (
	"testing"

	"github.com/genesysflow/go-genesys/database/migrations"
	"github.com/genesysflow/go-genesys/database/schema"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type orderMigration struct {
	name string
	up   func(*schema.Builder) error
}

func (m *orderMigration) Name() string                 { return m.name }
func (m *orderMigration) Up(b *schema.Builder) error   { return m.up(b) }
func (m *orderMigration) Down(b *schema.Builder) error { return nil }
func noop(*schema.Builder) error                       { return nil }
func createTeams(b *schema.Builder) error {
	return b.Create("teams", func(t *schema.Blueprint) { t.ID() })
}
func addColorToTeams(b *schema.Builder) error {
	return b.Table("teams", func(t *schema.Blueprint) { t.AddString("color").Nullable() })
}

// Two migrations made in the same second used to run alphabetically, so
// "add_color_to_teams" ran before "create_teams" and failed. They now run
// in the order they were registered; different timestamps still decide.
func TestSameSecondMigrationsRunInRegistrationOrder(t *testing.T) {
	later := &orderMigration{name: "2026_12_05_000000_a_later_one", up: noop}
	create := &orderMigration{name: "2026_12_04_192626_create_teams_table", up: createTeams}
	alter := &orderMigration{name: "2026_12_04_192626_add_color_to_teams_table", up: addColorToTeams}
	earlier := &orderMigration{name: "2026_12_04_100000_z_earlier_one", up: noop}

	m, _ := newSqliteMigrator(t, []migrations.Migration{later, create, alter, earlier})
	ran, err := m.Run()
	require.NoError(t, err)
	assert.Equal(t, []string{
		"2026_12_04_100000_z_earlier_one",
		"2026_12_04_192626_create_teams_table",
		"2026_12_04_192626_add_color_to_teams_table",
		"2026_12_05_000000_a_later_one",
	}, ran)
}

// Names without a timestamp keep sorting by name.
func TestUntimestampedMigrationsSortByName(t *testing.T) {
	b := &orderMigration{name: "b_second", up: noop}
	a := &orderMigration{name: "a_first", up: noop}
	m, _ := newSqliteMigrator(t, []migrations.Migration{b, a})
	ran, err := m.Run()
	require.NoError(t, err)
	assert.Equal(t, []string{"a_first", "b_second"}, ran)
}
