package database_test

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/genesysflow/go-genesys/database"
	"github.com/genesysflow/go-genesys/query"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sameDayUsers are created at times that straddle a page boundary within
// one day, where RFC 3339 text and SQLite's stored form disagree: as
// text, "2026-12-03T12:30:00Z" sorts after "2026-12-03 23:30:00+00:00".
var sameDayUsers = []time.Time{
	time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC),
	time.Date(2026, 12, 3, 12, 30, 0, 0, time.UTC),
	time.Date(2026, 12, 3, 23, 30, 0, 0, time.UTC),
	time.Date(2026, 12, 4, 1, 0, 0, 0, time.UTC),
	time.Date(2026, 12, 4, 2, 15, 0, 500, time.UTC),
}

func seedUsersAt(t *testing.T) {
	t.Helper()
	setupORM(t)
	for i, at := range sameDayUsers {
		user := &User{Name: fmt.Sprintf("User %d", i+1), Email: fmt.Sprintf("u%d@x.io", i+1)}
		require.NoError(t, database.Create(user))
		_, err := database.Default().Table("users").Where("id", user.ID).Update(map[string]any{"created_at": at})
		require.NoError(t, err)
	}
}

// Paging a model by a time column visits every row once, in order, even
// when a page ends mid-day.
func TestCursorPaginateByATimeColumn(t *testing.T) {
	seedUsersAt(t)

	var names []string
	cursor := ""
	for range len(sameDayUsers) + 1 {
		page, err := database.Query[User]().CursorPaginate(2, cursor, "created_at")
		require.NoError(t, err)
		for _, u := range page.Data {
			names = append(names, u.Name)
		}
		if cursor = page.NextCursor; cursor == "" {
			break
		}
	}
	assert.Equal(t, []string{"User 1", "User 2", "User 3", "User 4", "User 5"}, names)
}

// So does the untyped builder, which knows the column holds times only
// from the value it read.
func TestBuilderCursorPaginateByATimeColumn(t *testing.T) {
	seedUsersAt(t)

	var names []string
	cursor := ""
	for range len(sameDayUsers) + 1 {
		page, err := database.Default().Table("users").CursorPaginate(2, cursor, "created_at")
		require.NoError(t, err)
		for _, row := range page.Data {
			names = append(names, fmt.Sprint(row["name"]))
		}
		if cursor = page.NextCursor; cursor == "" {
			break
		}
	}
	assert.Equal(t, []string{"User 1", "User 2", "User 3", "User 4", "User 5"}, names)
}

// A cursor issued before times were marked - the time as bare RFC 3339
// text - still pages a model's time column correctly.
func TestCursorPaginateAcceptsAnUnmarkedTimeCursor(t *testing.T) {
	seedUsersAt(t)

	raw, err := json.Marshal(sameDayUsers[1])
	require.NoError(t, err)
	page, err := database.Query[User]().CursorPaginate(2, base64.RawURLEncoding.EncodeToString(raw), "created_at")
	require.NoError(t, err)
	require.Len(t, page.Data, 2)
	assert.Equal(t, "User 3", page.Data[0].Name)
	assert.Equal(t, "User 4", page.Data[1].Name)
}

// A time survives the round trip as a time.
func TestCursorRoundTripsATime(t *testing.T) {
	at := time.Date(2026, 12, 3, 23, 30, 0, 123456789, time.FixedZone("CET", 3600))
	decoded, err := query.DecodeCursor(query.EncodeCursor(at))
	require.NoError(t, err)
	require.IsType(t, time.Time{}, decoded)
	assert.True(t, at.Equal(decoded.(time.Time)))

	decoded, err = query.DecodeCursor(query.EncodeCursor(&at))
	require.NoError(t, err)
	assert.True(t, at.Equal(decoded.(time.Time)))

	_, err = query.DecodeCursor(base64.RawURLEncoding.EncodeToString([]byte(`{"time":"yesterday"}`)))
	assert.ErrorIs(t, err, query.ErrMalformedCursor)
}
