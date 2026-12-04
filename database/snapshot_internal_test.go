package database

import (
	"reflect"
	"testing"
)

type snapshotSmall struct {
	Model
	Name  string    `db:"name"`
	Posts []*string `rel:"hasMany"`
}

type snapshotScratch struct {
	Model
	Name    string     `db:"name"`
	Scratch [4096]byte `db:"-"`
}

// A fetched row's snapshot is a copy of the struct only while that copy
// carries little beyond the columns; a large inline field that is not a
// column would otherwise be held twice for every row.
func TestSnapshotFormFollowsUnmappedSize(t *testing.T) {
	small, err := metaFor(reflect.TypeFor[snapshotSmall]())
	if err != nil {
		t.Fatal(err)
	}
	if !small.copySnapshot {
		t.Error("a model with only columns and relation headers should snapshot as a copy")
	}

	scratch, err := metaFor(reflect.TypeFor[snapshotScratch]())
	if err != nil {
		t.Fatal(err)
	}
	if scratch.copySnapshot {
		t.Error("a model with a 4KB inline non-column field should snapshot as a column map")
	}
}
