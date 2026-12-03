package commands

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/genesysflow/go-genesys/foundation"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// goDirective returns the go directive of a go.mod's contents.
func goDirective(t *testing.T, goMod string) string {
	t.Helper()
	for line := range strings.Lines(goMod) {
		if version, ok := strings.CutPrefix(strings.TrimSpace(line), "go "); ok {
			return version
		}
	}
	t.Fatalf("no go directive in:\n%s", goMod)
	return ""
}

// A new project must be able to build the framework it depends on, so
// it declares at least the toolchain the framework itself requires.
func TestNewProjectDeclaresTheFrameworksToolchain(t *testing.T) {
	framework, err := os.ReadFile(filepath.Join("..", "..", "..", "go.mod"))
	require.NoError(t, err)

	assert.Equal(t, goDirective(t, string(framework)), goDirective(t, goMod("example.com/demo")),
		"minimumGo must track the go directive in the framework's go.mod")
}

// A new project is pinned to this release of the framework.
func TestNewProjectPinsThisRelease(t *testing.T) {
	assert.Contains(t, goMod("example.com/demo"),
		"github.com/genesysflow/go-genesys v"+foundation.Version+"\n")
}

// A new project carries notes for coding agents, naming the project.
func TestNewProjectWritesAgentNotes(t *testing.T) {
	content, err := loadTemplate("agents.md.tmpl")
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "AGENTS.md")
	require.NoError(t, generateFile(path, content, TemplateData{Name: "Shop", LowerName: "shop"}))

	written, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(string(written), "# Shop: notes for coding agents"))
	assert.Contains(t, string(written), "genesys vet")
}
