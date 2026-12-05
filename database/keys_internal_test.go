package database

import (
	"database/sql"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestKeyStringUnwrapsNullableKeys(t *testing.T) {
	five := int64(5)
	pfive := &five
	name := "abc"
	var nilPtr *int64
	var nilNull *sql.NullInt64

	assert.Equal(t, "5", keyString(int64(5)))
	assert.Equal(t, "5", keyString(&five))
	assert.Equal(t, "5", keyString(&pfive))
	assert.Equal(t, "abc", keyString(&name))
	assert.Equal(t, "5", keyString(sql.NullInt64{Int64: 5, Valid: true}))
	assert.Equal(t, "5", keyString(&sql.NullInt64{Int64: 5, Valid: true}))
	assert.Equal(t, "abc", keyString(sql.NullString{String: "abc", Valid: true}))
	assert.Equal(t, "", keyString(nilPtr))
	assert.Equal(t, "", keyString(nilNull))
	assert.Equal(t, "", keyString(sql.NullInt64{}))
	assert.Equal(t, "", keyString(nil))

	assert.Equal(t, int64(5), keyValue(&five))
	assert.Equal(t, int64(5), keyValue(sql.NullInt64{Int64: 5, Valid: true}))
	assert.Nil(t, keyValue(nilPtr))
	assert.Nil(t, keyValue(sql.NullInt64{}))
}
