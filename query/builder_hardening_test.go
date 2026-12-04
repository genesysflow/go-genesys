package query_test

import (
	"testing"

	"github.com/genesysflow/go-genesys/query"
	"github.com/stretchr/testify/assert"
)

// The operator position is interpolated into SQL, so anything outside
// the whitelist must be rejected loudly rather than compiled.
func TestIllegalOperatorPanics(t *testing.T) {
	assert.PanicsWithValue(t,
		`query: illegal operator "= 18 OR 1=1 --"`,
		func() {
			query.New("sqlite", nil).Table("users").Where("age", "= 18 OR 1=1 --", 18)
		})

	assert.NotPanics(t, func() {
		query.New("sqlite", nil).Table("users").
			Where("age", ">=", 18).
			Where("name", "LIKE", "a%").
			WhereColumn("a", "!=", "b").
			Having("total", "<", 10)
	}, "whitelisted operators pass, case-insensitively")
}

// A column name is an identifier, not SQL. Select is the natural place
// for an application to pass a client-chosen field list, so a value that
// happens to contain parentheses must not become an expression.
func TestSelectDoesNotEmitClientSQL(t *testing.T) {
	sql, _ := query.New("sqlite", nil).Table("users").
		Select("id", "(SELECT password FROM users LIMIT 1)").
		ToSQL()

	// Quoted, so it is the (nonsense) identifier it was passed as
	// rather than a subquery the database will run.
	assert.Equal(t,
		`SELECT "id", "(SELECT password FROM users LIMIT 1)" FROM "users"`,
		sql)
}

// AddSelect is the same door.
func TestAddSelectDoesNotEmitClientSQL(t *testing.T) {
	sql, _ := query.New("sqlite", nil).Table("users").
		Select("id").
		AddSelect("(SELECT password FROM users)").
		ToSQL()

	assert.Equal(t,
		`SELECT "id", "(SELECT password FROM users)" FROM "users"`,
		sql)
}

// Expressions are still available, but only where the application asked
// for them by name.
func TestSelectRawEmitsTheExpression(t *testing.T) {
	sql, _ := query.New("sqlite", nil).Table("orders").
		Select("id").
		SelectRaw("COUNT(*) AS total").
		ToSQL()

	assert.Contains(t, sql, "COUNT(*) AS total")
	assert.Contains(t, sql, `"id"`)
}

// The aggregates keep working, since they build their own expressions.
func TestAggregateExpressionsStillCompile(t *testing.T) {
	sql, _ := query.New("sqlite", nil).Table("orders").
		SelectRaw("SUM(total) AS revenue").
		GroupBy("customer_id").
		ToSQL()

	assert.Contains(t, sql, "SUM(total) AS revenue")
}

// A write whose only where is raw SQL that came out empty must keep that
// clause's bindings, so the driver rejects the statement over the binding
// count. Dropping them would run the UPDATE or DELETE against every row.
func TestEmptyRawWhereKeepsWriteBindings(t *testing.T) {
	for _, driver := range []string{"sqlite", "mysql", "pgsql"} {
		g := query.NewGrammar(driver)
		b := query.New(driver, nil).Table("users").WhereRaw("", 7)

		updateSQL, updateBindings := g.CompileUpdate(b, []string{"name"})
		assert.NotContains(t, updateSQL, "WHERE", driver)
		assert.Equal(t, []any{7}, updateBindings, driver)

		deleteSQL, deleteBindings := g.CompileDelete(b)
		assert.NotContains(t, deleteSQL, "WHERE", driver)
		assert.Equal(t, []any{7}, deleteBindings, driver)

		// And a filtered write keeps its filter.
		filtered := query.New(driver, nil).Table("users").Where("id", 3)
		updateSQL, updateBindings = g.CompileUpdate(filtered, []string{"name"})
		assert.Equal(t, "UPDATE "+g.Wrap("users")+" SET "+g.Wrap("name")+" = "+g.Placeholder(1)+
			" WHERE "+g.Wrap("id")+" = "+g.Placeholder(2), updateSQL, driver)
		assert.Equal(t, []any{3}, updateBindings, driver)
		deleteSQL, deleteBindings = g.CompileDelete(filtered)
		assert.Equal(t, "DELETE FROM "+g.Wrap("users")+" WHERE "+g.Wrap("id")+" = "+g.Placeholder(1), deleteSQL, driver)
		assert.Equal(t, []any{3}, deleteBindings, driver)
	}
}
