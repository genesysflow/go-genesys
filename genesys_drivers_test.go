package genesys

import (
	"testing"

	"github.com/genesysflow/go-genesys/cache"
	"github.com/genesysflow/go-genesys/container"
	"github.com/genesysflow/go-genesys/contracts"
	"github.com/genesysflow/go-genesys/filesystem"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Each driver name below used to boot and quietly run as something else
// - the memory cache, the log mailer, memory sessions, the console log -
// or panic on first use. Each now stops the boot, naming the value and
// what it may be.
func TestConfigureStopsTheBootOnAnUnknownDriver(t *testing.T) {
	cases := map[string]struct {
		file, content, want string
	}{
		"cache driver": {
			"cache", "default: memory\nstores:\n  memory:\n    driver: memroy\n",
			`cache store "memory" has unknown driver "memroy" (one of memory, file, redis)`,
		},
		"cache default": {
			"cache", "default: fiel\nstores:\n  file:\n    driver: file\n",
			`cache.default names store "fiel", which is not configured (stores: file; memory needs no configuration)`,
		},
		"filesystem driver": {
			"filesystem", "default: local\ndisks:\n  local:\n    driver: locl\n    root: storage/app\n",
			`disk "local" has unknown driver "locl" (one of local, s3)`,
		},
		"filesystem default": {
			"filesystem", "default: locl\ndisks:\n  local:\n    driver: local\n    root: storage/app\n",
			`filesystem.default names disk "locl", which is not configured (disks: local)`,
		},
		"mail driver": {
			"mail", "driver: smpt\n",
			`mail.driver is "smpt", which is not a mail driver (one of smtp, ses, resend, log, array)`,
		},
		"mail encryption": {
			"mail", "driver: smtp\nhost: localhost\nport: 1025\nencryption: startls\n",
			`mail.encryption is "startls", which is not an encryption (one of tls, starttls, none)`,
		},
		"session driver": {
			"session", "driver: memroy\n",
			`session.driver is "memroy", which is not a session driver (one of memory, file, database, redis)`,
		},
		"log channel": {
			"logging", "default: fiel\nchannels:\n  console:\n    driver: console\n  file:\n    driver: file\n",
			`logging.default names channel "fiel", which is not configured (channels: console, file)`,
		},
		"log channel driver": {
			"logging", "default: daily\nchannels:\n  daily:\n    driver: dialy\n",
			`logging channel "daily" has unknown driver "dialy" (one of console, file, json)`,
		},
		"log level": {
			"logging", "default: console\nlevel: deubg\n",
			`logging.level is "deubg", which is not a level (one of debug, info, warn, warning, error, fatal, panic)`,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			writeConfig(t, root, tc.file, tc.content)
			err := Configure(root).Create().Boot()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

// The scaffold's own configuration, and none at all, still boot.
func TestConfigureBootsTheDocumentedDriverDefaults(t *testing.T) {
	require.NoError(t, Configure(t.TempDir()).Create().Boot())

	root := t.TempDir()
	writeConfig(t, root, "cache", "default: memory\nstores:\n  memory:\n    driver: memory\n  file:\n    driver: file\n    path: storage/cache\n")
	writeConfig(t, root, "filesystem", "default: local\ndisks:\n  local:\n    driver: local\n    root: storage/app\n  s3:\n    driver: s3\n    bucket: b\n")
	writeConfig(t, root, "mail", "driver: log\nencryption: none\n")
	writeConfig(t, root, "session", "driver: file\nfiles: storage/sessions\n")
	writeConfig(t, root, "logging", "default: json\nlevel: INFO\nchannels:\n  console:\n    driver: console\n")
	require.NoError(t, Configure(root).Create().Boot())
}

// extendingProvider adds what the configuration names only in its Boot,
// after the framework's providers have booted.
type extendingProvider struct{}

func (extendingProvider) Register(contracts.Application) error { return nil }
func (extendingProvider) Provides() []string                   { return nil }
func (extendingProvider) Boot(app contracts.Application) error {
	container.MustResolve[*cache.Manager](app).Register("shared", cache.NewMemoryStore())
	manager := app.MustMake("filesystem").(*filesystem.Manager)
	manager.Extend("memory", func(map[string]any) (contracts.Filesystem, error) { return nil, nil })
	return nil
}

// A store an application provider registers, and a disk driver it adds,
// count: the configuration is checked once every provider has booted.
func TestConfigureChecksDriversAfterTheApplicationsProviders(t *testing.T) {
	root := t.TempDir()
	writeConfig(t, root, "cache", "default: shared\nstores:\n  shared:\n    driver: custom\n")
	writeConfig(t, root, "filesystem", "default: scratch\ndisks:\n  scratch:\n    driver: memory\n")
	require.NoError(t, Configure(root).WithProviders(extendingProvider{}).Create().Boot())
}

type queuedNote struct {
	ID    uint   `db:"id" json:"id"`
	Title string `db:"title" json:"title"`
}

type refreshNote struct {
	Note *queuedNote `json:"note" queue:"modle"`
}

func (refreshNote) Handle() error { return nil }

// A job WithJobs cannot register - a misspelt queue tag - stops the boot
// with the others' problems, instead of panicking out of Create.
func TestWithJobsReportsAMisspeltQueueTagAtBoot(t *testing.T) {
	var app interface{ Boot() error }
	require.NotPanics(t, func() { app = Configure(t.TempDir()).WithJobs(&refreshNote{}).Create() })
	err := app.Boot()
	require.Error(t, err)
	assert.Contains(t, err.Error(), `WithJobs: queue: refreshNote.Note has an unknown queue tag "modle" (the only one is queue:"model")`)
}
