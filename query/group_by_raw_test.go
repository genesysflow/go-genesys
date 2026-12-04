package query_test

import (
	"database/sql"
	"testing"

	"github.com/genesysflow/go-genesys/query"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGroupByRawCompilesWithBindingsBetweenWhereAndHaving(t *testing.T) {
	build := func(driver string) *query.Builder {
		return query.New(driver, nil).Table("clicks").
			SelectRaw("substr(created_at, 1, 10) AS day", "COUNT(*) AS n").
			Where("link_id", 7).
			GroupBy("link_id").
			GroupByRaw("substr(created_at, 1, ?)", 10).
			HavingRaw("COUNT(*) > ?", 2).
			OrHavingRaw("MAX(id) = ?", 99)
	}

	sqlStr, bindings := build("sqlite").ToSQL()
	assert.Equal(t,
		"SELECT substr(created_at, 1, 10) AS day, COUNT(*) AS n FROM `clicks` WHERE `link_id` = ? GROUP BY `link_id`, substr(created_at, 1, ?) HAVING COUNT(*) > ? OR MAX(id) = ?",
		sqlStr)
	assert.Equal(t, []any{7, 10, 2, 99}, bindings)

	sqlStr, bindings = build("pgsql").ToSQL()
	assert.Equal(t,
		`SELECT substr(created_at, 1, 10) AS day, COUNT(*) AS n FROM "clicks" WHERE "link_id" = $1 GROUP BY "link_id", substr(created_at, 1, $2) HAVING COUNT(*) > $3 OR MAX(id) = $4`,
		sqlStr)
	assert.Equal(t, []any{7, 10, 2, 99}, bindings)
}

func TestGroupByRawRunsOnSQLite(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	defer db.Close()
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TABLE clicks (id INTEGER PRIMARY KEY, created_at TEXT)`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO clicks (created_at) VALUES
		('2026-12-01 10:00:00'), ('2026-12-01 11:00:00'), ('2026-12-02 09:00:00')`)
	require.NoError(t, err)

	rows, err := query.New("sqlite", db).Table("clicks").
		SelectRaw("date(created_at) AS day", "COUNT(*) AS n").
		GroupByRaw("date(created_at)").
		OrderBy("day").
		Get()
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, "2026-12-01", rows[0]["day"])
	assert.EqualValues(t, 2, rows[0]["n"])

	// Counting a grouped query counts the groups, bindings included.
	n, err := query.New("sqlite", db).Table("clicks").
		Where("id", ">", 0).
		GroupByRaw("substr(created_at, 1, ?)", 10).
		Count()
	require.NoError(t, err)
	assert.EqualValues(t, 2, n)
}
