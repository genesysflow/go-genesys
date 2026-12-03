package validation_test

import (
	"testing"
	"time"

	"github.com/genesysflow/go-genesys/validation"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A pointer field binds from a form or query value as its element would,
// and an empty value is still null.
func TestSometimesBindsPointersFromText(t *testing.T) {
	var due validation.Sometimes[*string]
	require.NoError(t, due.UnmarshalText([]byte("2026-12-03")))
	require.NotNil(t, due.Value)
	assert.Equal(t, "2026-12-03", *due.Value)
	assert.True(t, due.Present())

	var count validation.Sometimes[*int]
	require.NoError(t, count.UnmarshalText([]byte("7")))
	require.NotNil(t, count.Value)
	assert.Equal(t, 7, *count.Value)

	var at validation.Sometimes[*time.Time]
	require.NoError(t, at.UnmarshalText([]byte("2026-12-03T10:00:00Z")))
	require.NotNil(t, at.Value)
	assert.Equal(t, 2026, at.Value.Year())

	var cleared validation.Sometimes[*string]
	require.NoError(t, cleared.UnmarshalText(nil))
	assert.True(t, cleared.Set)
	assert.True(t, cleared.Null)
	assert.Nil(t, cleared.Value)

	var bad validation.Sometimes[*int]
	assert.Error(t, bad.UnmarshalText([]byte("seven")))
}
