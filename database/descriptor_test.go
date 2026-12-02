package database_test

import (
	"testing"

	"github.com/genesysflow/go-genesys/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTableForQueriesItsModel(t *testing.T) {
	setupORM(t)
	users := database.TableFor[User]()
	assert.Equal(t, "users", users.TableName())

	require.NoError(t, database.Create(&User{Name: "Alice", Email: "alice@example.com"}))
	found, err := users.Query().Where("email", "alice@example.com").First()
	require.NoError(t, err)
	assert.Equal(t, "Alice", found.Name)

	again, err := users.Find(found.ID)
	require.NoError(t, err)
	assert.Equal(t, "Alice", again.Name)
}

type badRelationKind struct {
	database.Model
	Owner *User `rel:"belongsToo"`
}

type badRelationField struct {
	database.Model
	Posts *BlogPost `rel:"hasMany"`
}

type badCast struct {
	database.Model
	Secret int `db:"secret,encrypted"`
}

type pointsAtBad struct {
	database.Model
	Bad *badRelationKind `rel:"belongsTo"`
}

// A model whose tags are wrong is refused when its descriptor is built -
// as the program starts - not on the first query that loads it.
func TestTableForRefusesAMalformedModel(t *testing.T) {
	for name, build := range map[string]func(){
		"unknown kind":   func() { database.TableFor[badRelationKind]() },
		"wrong field":    func() { database.TableFor[badRelationField]() },
		"unknown cast":   func() { database.TableFor[badCast]() },
		"related is bad": func() { database.TableFor[pointsAtBad]() },
	} {
		t.Run(name, func(t *testing.T) {
			assert.Panics(t, build)
		})
	}

	defer func() {
		assert.Contains(t, recover().(error).Error(), `unknown relation kind "belongsToo"`)
	}()
	database.TableFor[badRelationKind]()
}
