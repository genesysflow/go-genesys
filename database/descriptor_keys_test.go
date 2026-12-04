package database_test

import (
	"testing"

	"github.com/genesysflow/go-genesys/database"
	"github.com/stretchr/testify/assert"
)

type keyOwner struct {
	database.Model
	Name string `db:"name"`
}

// rel:"belongsTo,fk:ownr_id" with the column spelt owner_id.
type misspeltBelongsTo struct {
	database.Model
	OwnerID int64     `db:"owner_id"`
	Owner   *keyOwner `rel:"belongsTo,fk:ownr_id"`
}

// The default fk (owner_id) is not a field.
type missingBelongsToField struct {
	database.Model
	Owner *keyOwner `rel:"belongsTo"`
}

// hasMany's fk lives on the related model, which has no such column.
type misspeltHasMany struct {
	database.Model
	Children []*keyChild `rel:"hasMany,fk:parnt_id"`
}

type keyChild struct {
	database.Model
	ParentID int64 `db:"parent_id"`
}

// An owner key that is not a column of the related model.
type misspeltOwnerKey struct {
	database.Model
	OwnerID int64     `db:"owner_id"`
	Owner   *keyOwner `rel:"belongsTo,fk:owner_id,ok:uuid"`
}

// A through relation's second key on the related model.
type misspeltThrough struct {
	database.Model
	Children []*keyChild `rel:"hasManyThrough,through:links,sk:parnt_id"`
}

// morphTo needs its <as>_type and <as>_id columns on the model itself.
type missingMorphColumns struct {
	database.Model
	Subject any `rel:"morphTo,as:subject"`
}

// Pivot and intermediate tables are not models: their names cannot be
// checked without the database, so a misspelt pivot is not refused.
type pivotNotChecked struct {
	database.Model
	Owners []*keyOwner `rel:"belongsToMany,pivot:project_usr,pfk:prj_id,prk:usr_id"`
}

// morphMany reads only <as>_id from the related model's fields; its
// <as>_type column is matched in SQL and need not be a field.
type morphWithoutTypeField struct {
	database.Model
	Comments []*morphComment `rel:"morphMany,as:commentable"`
}

type morphComment struct {
	database.Model
	CommentableID int64 `db:"commentable_id"`
}

// A morphMany whose related model lacks the <as>_id column is refused.
type morphMissingID struct {
	database.Model
	Comments []*keyOwner `rel:"morphMany,as:commentable"`
}

type wellFormedKeys struct {
	database.Model
	OwnerID  *int64      `db:"owner_id"`
	Owner    *keyOwner   `rel:"belongsTo"`
	Children []*keyChild `rel:"hasMany,fk:parent_id"`
}

// untaggedOwnerID's OwnerID has no db tag, so it is read as "owner_i_d" -
// not the "owner_id" its belongsTo joins on.
type untaggedOwnerID struct {
	database.Model
	OwnerID int64
	Owner   *keyOwner `rel:"belongsTo"`
}

func TestTableForRefusesRelationKeysThatAreNotColumns(t *testing.T) {
	cases := map[string]struct {
		build func()
		want  string
	}{
		"belongsTo fk": {func() { database.TableFor[misspeltBelongsTo]() },
			`misspeltBelongsTo.Owner: the foreign key "ownr_id" is not a column of misspelt_belongs_tos`},
		"belongsTo default fk": {func() { database.TableFor[missingBelongsToField]() },
			`the foreign key "owner_id" is not a column`},
		"hasMany fk on the related model": {func() { database.TableFor[misspeltHasMany]() },
			`misspeltHasMany.Children: the foreign key "parnt_id" is not a column of key_children`},
		"owner key on the related model": {func() { database.TableFor[misspeltOwnerKey]() },
			`the owner key "uuid" is not a column of key_owners`},
		"through second key": {func() { database.TableFor[misspeltThrough]() },
			`the second key "parnt_id" is not a column of key_children`},
		"morphTo columns": {func() { database.TableFor[missingMorphColumns]() },
			`is not a column of missing_morph_columns`},
		"an untagged OwnerID": {func() { database.TableFor[untaggedOwnerID]() },
			`the field untaggedOwnerID.OwnerID, which has no db tag, is read as "owner_i_d"; tag it db:"owner_id"`},
		"morphMany id column": {func() { database.TableFor[morphMissingID]() },
			`the morph id column "commentable_id" is not a column of key_owners`},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			defer func() {
				r := recover()
				if !assert.NotNil(t, r, "TableFor did not refuse the model") {
					return
				}
				assert.Contains(t, r.(error).Error(), tc.want)
			}()
			tc.build()
		})
	}

	assert.NotPanics(t, func() { database.TableFor[pivotNotChecked]() })
	assert.NotPanics(t, func() { database.TableFor[wellFormedKeys]() })
	assert.NotPanics(t, func() { database.TableFor[morphWithoutTypeField]() })
}
