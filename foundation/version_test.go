package foundation_test

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/genesysflow/go-genesys/foundation"
	"github.com/stretchr/testify/require"
)

// Version is what `genesys new` pins a new project to, so a release that
// forgets to bump it starts every new project on an old framework. It
// must name the newest release in the changelog.
func TestVersionIsTheLatestRelease(t *testing.T) {
	changelog, err := os.ReadFile(filepath.Join("..", "CHANGELOG.md"))
	require.NoError(t, err)

	latest := regexp.MustCompile(`(?m)^## \[(\d+\.\d+\.\d+)\]`).FindSubmatch(changelog)
	require.NotNil(t, latest, "no released version found in CHANGELOG.md")
	require.Equal(t, string(latest[1]), foundation.Version,
		"bump foundation.Version to match the newest release in CHANGELOG.md")
}
