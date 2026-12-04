package modelgen_test

import (
	"strings"
	"testing"

	"github.com/genesysflow/go-genesys/database/modelgen"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The database package runs any struct as a model; the generator used to
// skip every one that did not embed database.Model, silently.
const plainModels = `package models

import "github.com/genesysflow/go-genesys/database"

// Shared columns, embedded by models: not a table of its own.
type Audit struct {
	CreatedBy int64 ` + "`db:\"created_by\"`" + `
}

// A model without database.Model, found by its db tags.
type Setting struct {
	Key   string ` + "`db:\"key\"`" + `
	Value string ` + "`db:\"value\"`" + `
}

// Found through the tags of the struct it embeds.
type Invoice struct {
	Audit
	Total int64
}

// Found by its TableName method alone.
type Counter struct {
	Name string
	Hits int64
}

func (*Counter) TableName() string { return "counters" }

// Found by a relation.
type Membership struct {
	Owner *database.Model ` + "`rel:\"belongsTo,fk:owner_id\"`" + `
	OwnerID int64 ` + "`db:\"owner_id\"`" + `
}

// Neither marked nor exported: plain Go types, no descriptors.
type Options struct{ Verbose bool }
type row struct {
	N int ` + "`db:\"n\"`" + `
}
`

func TestGenerateDescribesModelsWithoutDatabaseModel(t *testing.T) {
	dir := modelsDir(t, map[string]string{"models.go": plainModels})
	source, err := modelgen.Generate(dir)
	require.NoError(t, err)
	out := strings.Join(strings.Fields(string(source)), " ") // gofmt aligns columns

	for _, want := range []string{
		"var Settings = struct {", "database.TableFor[Setting]()", `Key: "key",`, `Value: "value",`,
		"var Invoices = struct {", "database.TableFor[Invoice]()", `CreatedBy: "created_by",`, `Total: "total",`,
		"var Counters = struct {", "database.TableFor[Counter]()", `Hits: "hits",`,
		"var Memberships = struct {", `Owner: "Owner",`,
	} {
		assert.Contains(t, out, want)
	}
	for _, skipped := range []string{"TableFor[Audit]", "TableFor[Options]", "TableFor[row]"} {
		assert.NotContains(t, out, skipped)
	}
}
