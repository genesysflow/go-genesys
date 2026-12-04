package tests

import (
	"testing"

	"github.com/genesysflow/go-genesys/database/modelgen"
)

// The table descriptors are generated from the models; a model changed
// without regenerating them fails here, naming the fix.
func TestTableDescriptorsAreUpToDate(t *testing.T) {
	if err := modelgen.Check("../app/models"); err != nil {
		t.Fatal(err, "\n\trun: go generate ./app/models")
	}
}
