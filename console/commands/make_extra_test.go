package commands

import (
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/genesysflow/go-genesys/foundation"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestGeneratorTemplatesProduceValidGo renders each generator template and
// parses the output, so a broken template fails in CI rather than at
// `genesys make:*` time.
func TestGeneratorTemplatesProduceValidGo(t *testing.T) {
	templates := []string{
		"model.go.tmpl",
		"job.go.tmpl",
		"event.go.tmpl",
		"listener.go.tmpl",
		"seeder.go.tmpl",
		"request.go.tmpl",
		"command.go.tmpl",
		"policy.go.tmpl",
	}

	for _, name := range templates {
		t.Run(name, func(t *testing.T) {
			content, err := render(name, map[string]string{
				"Name":      "Example",
				"LowerName": "example",
				"TableName": "examples",
			})
			require.NoError(t, err)

			_, err = parser.ParseFile(token.NewFileSet(), "generated.go", content, parser.AllErrors)
			assert.NoError(t, err, "template %s must render valid Go:\n%s", name, content)
		})
	}
}

// Any valid go.mod is read correctly, not only the shape `genesys new`
// writes.
func TestAppModuleReadsAnyValidGoMod(t *testing.T) {
	for name, goMod := range map[string]string{
		"plain":    "module example.com/shop\n\ngo 1.26.0\n",
		"comment":  "module example.com/shop // application module\n",
		"tab":      "module\texample.com/shop\n",
		"quoted":   "module \"example.com/shop\"\n",
		"preamble": "// The shop.\n\nmodule example.com/shop\n",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte(goMod), 0o600))
			module, err := appModule(dir)
			require.NoError(t, err)
			assert.Equal(t, "example.com/shop", module)
		})
	}

	_, err := appModule(t.TempDir())
	assert.Error(t, err, "no go.mod")
}

// eventsDir writes app/events with the given source and returns the
// application root.
func eventsDir(t *testing.T, source string) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "app", "events")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "events.go"), []byte(source), 0o600))
	return root
}

// --event names a type that exists in app/events, however it is typed;
// one that does not exist is refused, naming the ones that do.
func TestResolveEvent(t *testing.T) {
	root := eventsDir(t, `package events

type OrderShipped struct{}
type OTPRequested struct{}
type internalOnly struct{}
`)

	for asked, want := range map[string]string{
		"OrderShipped":  "OrderShipped",
		"order_shipped": "OrderShipped",
		"OTPRequested":  "OTPRequested",
		"otp_requested": "OTPRequested",
	} {
		got, err := resolveEvent(root, asked)
		require.NoError(t, err, asked)
		assert.Equal(t, want, got, asked)
	}

	_, err := resolveEvent(root, "OrderShiped")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "OTPRequested, OrderShipped", "the error lists the events that exist")
	assert.NotContains(t, err.Error(), "internalOnly")

	_, err = resolveEvent(t.TempDir(), "OrderShipped")
	assert.ErrorContains(t, err, "make:event OrderShipped")
}

// A listener for an event that does not exist is not written at all.
func TestMakeListenerRefusesAnUnknownEvent(t *testing.T) {
	root := eventsDir(t, "package events\n\ntype OrderShipped struct{}\n")
	require.NoError(t, os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/shop\n"), 0o600))
	app := foundation.New(root)
	require.NoError(t, app.Boot())

	cmd := MakeListenerCommand(app)
	cmd.SetArgs([]string{"SendReceipt", "--event", "OrderShiped"})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	require.Error(t, cmd.Execute())
	assert.NoFileExists(t, filepath.Join(root, "app", "listeners", "send_receipt.go"))

	cmd = MakeListenerCommand(app)
	cmd.SetArgs([]string{"SendReceipt", "--event", "order_shipped"})
	cmd.SetOut(io.Discard)
	require.NoError(t, cmd.Execute())
	written, err := os.ReadFile(filepath.Join(root, "app", "listeners", "send_receipt.go"))
	require.NoError(t, err)
	// Aliased, so it compiles whatever package name app/events declares.
	assert.Contains(t, string(written), `import events "example.com/shop/app/events"`)
	assert.Contains(t, string(written), "event *events.OrderShipped")
}

// Types the listener could not name are not offered: one in a file the
// build excludes, and a generic one, which would need type arguments.
func TestResolveEventSkipsTypesAListenerCannotName(t *testing.T) {
	root := eventsDir(t, "package events\n\ntype OrderShipped struct{}\n\ntype Envelope[T any] struct{ Payload T }\n")
	require.NoError(t, os.WriteFile(filepath.Join(root, "app", "events", "excluded.go"),
		[]byte("//go:build never\n\npackage events\n\ntype Hidden struct{}\n"), 0o600))

	_, err := resolveEvent(root, "Hidden")
	assert.Error(t, err, "a type in an excluded file is not in the package")
	_, err = resolveEvent(root, "Envelope")
	assert.Error(t, err, "a generic type cannot be named without type arguments")
	got, err := resolveEvent(root, "OrderShipped")
	require.NoError(t, err)
	assert.Equal(t, "OrderShipped", got)
}
