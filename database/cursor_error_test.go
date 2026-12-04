package database_test

import (
	"net/http"
	"testing"

	"github.com/genesysflow/go-genesys/database"
	frameworkerrors "github.com/genesysflow/go-genesys/errors"
	"github.com/genesysflow/go-genesys/query"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModelCursorPaginateRejectsMalformedCursorWith400(t *testing.T) {
	seedManyUsers(t, 3)

	_, err := database.Query[User]().CursorPaginate(2, "not-a-cursor!")
	require.Error(t, err)
	assert.ErrorIs(t, err, query.ErrMalformedCursor)
	assert.Equal(t, http.StatusBadRequest, frameworkerrors.StatusCode(err))
}
