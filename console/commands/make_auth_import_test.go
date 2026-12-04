package commands

import (
	"go/format"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// make:auth adds imports to files the developer owns, so the edit has to
// leave them valid and grouped as gofmt keeps them.
func TestEnsureImport(t *testing.T) {
	block := "package bootstrap\n\nimport (\n\t\"example.com/shop/routes\"\n\n\t\"github.com/genesysflow/go-genesys\"\n\t\"github.com/genesysflow/go-genesys/foundation\"\n)\n\nfunc App() {}\n"

	out, name, err := ensureImport(block, "github.com/genesysflow/go-genesys/auth", "genesysauth")
	require.NoError(t, err)
	assert.Equal(t, "genesysauth", name)
	out, name, err = ensureImport(out, "example.com/shop/app/models", "models")
	require.NoError(t, err)
	assert.Equal(t, "models", name)
	formatted, err := format.Source([]byte(out))
	require.NoError(t, err)
	assert.Equal(t, "package bootstrap\n\nimport (\n\t\"example.com/shop/app/models\"\n\t\"example.com/shop/routes\"\n\n\t\"github.com/genesysflow/go-genesys\"\n\tgenesysauth \"github.com/genesysflow/go-genesys/auth\"\n\t\"github.com/genesysflow/go-genesys/foundation\"\n)\n\nfunc App() {}\n", string(formatted))

	// Already imported: used under the name it has.
	_, name, err = ensureImport(out, "github.com/genesysflow/go-genesys/auth", "other")
	require.NoError(t, err)
	assert.Equal(t, "genesysauth", name)

	// A single-line import becomes a block, the new one in a group of
	// its own.
	single := "package routes\n\nimport \"github.com/genesysflow/go-genesys/http\"\n\nfunc Web() {}\n"
	out, name, err = ensureImport(single, "example.com/shop/app/http/auth", "appauth")
	require.NoError(t, err)
	assert.Equal(t, "appauth", name)
	formatted, err = format.Source([]byte(out))
	require.NoError(t, err)
	assert.Equal(t, "package routes\n\nimport (\n\t\"github.com/genesysflow/go-genesys/http\"\n\n\tappauth \"example.com/shop/app/http/auth\"\n)\n\nfunc Web() {}\n", string(formatted))

	// A name already taken by another package is refused.
	_, _, err = ensureImport("package x\n\nimport (\n\tmodels \"example.com/other/models\"\n)\n", "example.com/shop/app/models", "models")
	assert.Error(t, err)
}
