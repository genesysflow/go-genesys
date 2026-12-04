package foundation

import (
	"testing"

	appproviders "github.com/genesysflow/go-genesys/foundation/internal/fixture/providers"
	"github.com/genesysflow/go-genesys/providers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An application's providers.AppServiceProvider shares its printed type
// name, *providers.AppServiceProvider, with the framework's. Both must
// boot: they are different types in different packages.
func TestSameNamedProvidersInDifferentPackagesBothBoot(t *testing.T) {
	app := New(t.TempDir())
	require.NoError(t, app.Register(&providers.AppServiceProvider{}))

	own := &appproviders.AppServiceProvider{}
	require.NoError(t, app.Register(own))
	require.True(t, own.Registered)

	require.NoError(t, app.Boot())
	assert.True(t, own.Booted, "the application's AppServiceProvider.Boot never ran")
}

// Registered after boot, it boots at once - also under its own name.
func TestSameNamedProviderRegisteredAfterBootBoots(t *testing.T) {
	app := New(t.TempDir())
	require.NoError(t, app.Register(&providers.AppServiceProvider{}))
	require.NoError(t, app.Boot())

	own := &appproviders.AppServiceProvider{}
	require.NoError(t, app.Register(own))
	assert.True(t, own.Booted)
}
