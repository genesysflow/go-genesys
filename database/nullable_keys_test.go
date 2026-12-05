package database_test

import (
	"database/sql"
	"testing"

	"github.com/genesysflow/go-genesys/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Nullable keys: a *int64 or sql.NullInt64 foreign key used to be
// compared by its pointer address (fmt.Sprint of a pointer), so eager
// loading matched nothing.

type NullTeam struct {
	database.Model
	Name    string        `db:"name"`
	ExtID   sql.NullInt64 `db:"ext_id"`
	Members []*NullMember `rel:"hasMany,fk:team_id"`
	Lead    *NullLead     `rel:"hasOne,fk:team_id"`
	Labels  []NullLabel   `rel:"belongsToMany,ok:ext_id,pivot:label_team,pfk:team_ext,prk:label_ext"`
}

type NullMember struct {
	database.Model
	Name   string    `db:"name"`
	TeamID *int64    `db:"team_id"`
	Team   *NullTeam `rel:"belongsTo,fk:team_id"`
}

type NullLead struct {
	database.Model
	Name   string        `db:"name"`
	TeamID sql.NullInt64 `db:"team_id"`
	Team   *NullTeam     `rel:"belongsTo,fk:team_id"`
}

type NullLabel struct {
	database.Model
	Name  string        `db:"name"`
	ExtID sql.NullInt64 `db:"ext_id"`
}

func setupNullKeys(t *testing.T) (red, blue *NullTeam) {
	t.Helper()
	manager := database.NewManager(database.Config{
		Default:     "test",
		Connections: map[string]database.ConnectionConfig{"test": {Driver: "sqlite", Database: ":memory:"}},
	})
	t.Cleanup(func() {
		database.SetDefault(nil)
		manager.Close()
	})
	database.SetDefault(manager)
	for _, stmt := range []string{
		`CREATE TABLE null_teams (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT, ext_id INTEGER, created_at TIMESTAMP, updated_at TIMESTAMP)`,
		`CREATE TABLE null_members (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT, team_id INTEGER NULL, created_at TIMESTAMP, updated_at TIMESTAMP)`,
		`CREATE TABLE null_leads (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT, team_id INTEGER NULL, created_at TIMESTAMP, updated_at TIMESTAMP)`,
		`CREATE TABLE null_labels (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT, ext_id INTEGER NULL, created_at TIMESTAMP, updated_at TIMESTAMP)`,
		`CREATE TABLE label_team (team_ext INTEGER, label_ext INTEGER)`,
	} {
		_, err := manager.Statement(stmt)
		require.NoError(t, err)
	}

	red = &NullTeam{Name: "red", ExtID: sql.NullInt64{Int64: 70, Valid: true}}
	blue = &NullTeam{Name: "blue"} // NULL ext_id
	require.NoError(t, database.Create(red))
	require.NoError(t, database.Create(blue))

	redID := red.ID
	require.NoError(t, database.Create(&NullMember{Name: "ann", TeamID: &redID}))
	require.NoError(t, database.Create(&NullMember{Name: "bo", TeamID: &redID}))
	require.NoError(t, database.Create(&NullMember{Name: "cy"})) // no team

	require.NoError(t, database.Create(&NullLead{Name: "lee", TeamID: sql.NullInt64{Int64: red.ID, Valid: true}}))
	require.NoError(t, database.Create(&NullLead{Name: "nil"}))

	require.NoError(t, database.Create(&NullLabel{Name: "urgent", ExtID: sql.NullInt64{Int64: 900, Valid: true}}))
	require.NoError(t, database.Create(&NullLabel{Name: "orphan"}))
	_, err := manager.Statement(`INSERT INTO label_team (team_ext, label_ext) VALUES (70, 900)`)
	require.NoError(t, err)
	return red, blue
}

func TestBelongsToWithPointerForeignKey(t *testing.T) {
	setupNullKeys(t)

	members, err := database.Query[NullMember]().With("Team").OrderBy("id").Get()
	require.NoError(t, err)
	require.Len(t, members, 3)
	require.NotNil(t, members[0].Team, "ann's team")
	assert.Equal(t, "red", members[0].Team.Name)
	require.NotNil(t, members[1].Team)
	assert.Equal(t, "red", members[1].Team.Name)
	assert.Nil(t, members[2].Team, "a NULL team_id loads no team")
}

func TestBelongsToWithNullInt64ForeignKey(t *testing.T) {
	setupNullKeys(t)

	leads, err := database.Query[NullLead]().With("Team").OrderBy("id").Get()
	require.NoError(t, err)
	require.Len(t, leads, 2)
	require.NotNil(t, leads[0].Team)
	assert.Equal(t, "red", leads[0].Team.Name)
	assert.Nil(t, leads[1].Team)
}

func TestHasManyAndHasOneWithNullableForeignKeys(t *testing.T) {
	red, blue := setupNullKeys(t)

	teams, err := database.Query[NullTeam]().With("Members", "Lead").OrderBy("id").Get()
	require.NoError(t, err)
	require.Len(t, teams, 2)
	assert.Equal(t, red.ID, teams[0].ID)
	require.Len(t, teams[0].Members, 2)
	assert.Equal(t, "ann", teams[0].Members[0].Name)
	require.NotNil(t, teams[0].Lead)
	assert.Equal(t, "lee", teams[0].Lead.Name)

	assert.Equal(t, blue.ID, teams[1].ID)
	assert.Empty(t, teams[1].Members)
	assert.Nil(t, teams[1].Lead)
}

func TestBelongsToManyWithNullableOwnerKey(t *testing.T) {
	setupNullKeys(t)

	teams, err := database.Query[NullTeam]().With("Labels").OrderBy("id").Get()
	require.NoError(t, err)
	require.Len(t, teams, 2)
	require.Len(t, teams[0].Labels, 1)
	assert.Equal(t, "urgent", teams[0].Labels[0].Name)
	assert.Empty(t, teams[1].Labels, "a NULL owner key links nothing")
}

// Reloading after the key is cleared must not keep the old relation.
func TestBelongsToReloadClearsStaleRelation(t *testing.T) {
	setupNullKeys(t)

	member, err := database.Query[NullMember]().With("Team").Where("name", "ann").First()
	require.NoError(t, err)
	require.NotNil(t, member.Team)

	member.TeamID = nil
	require.NoError(t, database.Load(member, "Team"))
	assert.Nil(t, member.Team)
}
