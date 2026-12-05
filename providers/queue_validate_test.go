package providers

import (
	"testing"

	"github.com/genesysflow/go-genesys/config"
	"github.com/genesysflow/go-genesys/queue"
	"github.com/genesysflow/go-genesys/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func bootQueue(t *testing.T, cfg map[string]any) (*queue.Manager, error) {
	t.Helper()
	loaded := config.New()
	for key, value := range cfg {
		loaded.Set(key, value)
	}
	app := testutil.NewMockApplicationWithConfig(loaded)
	provider := &QueueServiceProvider{}
	require.NoError(t, provider.Register(app))
	return provider.manager, provider.Boot(app)
}

// No queue configuration at all is Laravel's default: the sync driver.
func TestQueueWithoutConfigurationDefaultsToSync(t *testing.T) {
	manager, err := bootQueue(t, nil)
	require.NoError(t, err)
	assert.Equal(t, "sync", manager.DefaultConnection())
}

// Each of these used to boot and then run jobs inline, or panic on the
// first dispatch. Each is now a boot error that says what is wrong.
func TestQueueConfigurationMistakesStopTheBoot(t *testing.T) {
	cases := map[string]struct {
		queue map[string]any
		want  string
	}{
		"unknown driver": {
			queue: map[string]any{
				"default":     "database",
				"connections": map[string]any{"database": map[string]any{"driver": "databse"}},
			},
			want: `queue connection "database" has unknown driver "databse"`,
		},
		"missing driver": {
			queue: map[string]any{
				"default":     "jobs",
				"connections": map[string]any{"jobs": map[string]any{"table": "jobs"}},
			},
			want: `queue connection "jobs" has no driver`,
		},
		"default names no connection": {
			queue: map[string]any{
				"default":     "databse",
				"connections": map[string]any{"database": map[string]any{"driver": "database"}},
			},
			want: `queue.default names connection "databse", which is not configured`,
		},
		"misspelt default key": {
			queue: map[string]any{
				"defualt":     "database",
				"connections": map[string]any{"database": map[string]any{"driver": "database"}},
			},
			want: "config/queue.yaml sets no default connection",
		},
		"connection is not a section": {
			queue: map[string]any{
				"default":     "redis",
				"connections": map[string]any{"redis": "localhost:6379"},
			},
			want: `queue connection "redis" must be a section`,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := bootQueue(t, map[string]any{"queue": tc.queue})
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

// The built-in connections need no configuration of their own, and a
// configured database connection is not opened to boot.
func TestQueueDefaultMayNameABuiltInConnection(t *testing.T) {
	for _, name := range []string{"sync", "memory", "database"} {
		manager, err := bootQueue(t, map[string]any{"queue": map[string]any{
			"default":     name,
			"connections": map[string]any{"database": map[string]any{"driver": "database"}},
		}})
		require.NoError(t, err, name)
		assert.Equal(t, name, manager.DefaultConnection())
	}
}
