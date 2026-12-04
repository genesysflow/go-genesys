package query_test

import (
	"database/sql"
	"encoding/base64"
	"errors"
	"net/http"
	"testing"

	frameworkerrors "github.com/genesysflow/go-genesys/errors"
	"github.com/genesysflow/go-genesys/query"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

// A tampered ?cursor= is the client's mistake: it must answer 400, not
// a 500, and be recognisable with errors.Is.
func TestMalformedCursorIsABadRequest(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE items (id INTEGER PRIMARY KEY)`)
	require.NoError(t, err)

	for name, cursor := range map[string]string{
		"not base64": "!!!",
		"not json":   base64.RawURLEncoding.EncodeToString([]byte("{oops")),
		"an object":  base64.RawURLEncoding.EncodeToString([]byte(`{"id":1}`)),
		"an array":   base64.RawURLEncoding.EncodeToString([]byte(`[1,2]`)),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := query.New("sqlite", db).Table("items").CursorPaginate(10, cursor)
			require.Error(t, err)
			assert.ErrorIs(t, err, query.ErrMalformedCursor)
			assert.Equal(t, http.StatusBadRequest, frameworkerrors.StatusCode(err))

			// Wrapped by the caller, it still answers 400.
			wrapped := errors.Join(errors.New("listing items"), err)
			assert.Equal(t, http.StatusBadRequest, frameworkerrors.StatusCode(wrapped))
			code, message, ok := frameworkerrors.ExplicitStatus(err)
			assert.True(t, ok)
			assert.Equal(t, http.StatusBadRequest, code)
			assert.NotEmpty(t, message)
		})
	}

	// What EncodeCursor produced still decodes, null included.
	for _, v := range []any{int64(5), "abc", nil} {
		_, err := query.DecodeCursor(query.EncodeCursor(v))
		assert.NoError(t, err, "%v", v)
	}
}
