package database_test

import (
	"encoding/json"
	"testing"

	"github.com/genesysflow/go-genesys/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModelPaginatorLinks(t *testing.T) {
	seedManyUsers(t, 7)

	page, err := database.Query[User]().OrderBy("id").Paginate(2, 3)
	require.NoError(t, err)
	current := "/users?q=ann&page=2"
	assert.True(t, page.HasPages())
	assert.True(t, page.HasMorePages())
	assert.True(t, page.HasPrevious())
	assert.Equal(t, "/users?page=3&q=ann", page.NextPageURL(current))
	assert.Equal(t, "/users?page=1&q=ann", page.PreviousPageURL(current))
	assert.Equal(t, []int{1, 2, 3}, page.Window(1))

	last, err := database.Query[User]().OrderBy("id").Paginate(3, 3)
	require.NoError(t, err)
	assert.True(t, last.OnLastPage())
	assert.Equal(t, "", last.NextPageURL(current))

	// The helpers are methods only: the JSON clients read is unchanged.
	raw, err := json.Marshal(page)
	require.NoError(t, err)
	var shape map[string]any
	require.NoError(t, json.Unmarshal(raw, &shape))
	keys := make([]string, 0, len(shape))
	for k := range shape {
		keys = append(keys, k)
	}
	assert.ElementsMatch(t, []string{"data", "total", "per_page", "current_page", "last_page", "from", "to"}, keys)
}
