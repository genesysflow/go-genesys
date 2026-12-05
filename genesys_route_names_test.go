package genesys

import (
	"io"
	"testing"

	"github.com/genesysflow/go-genesys/console"
	"github.com/genesysflow/go-genesys/container"
	"github.com/genesysflow/go-genesys/http"
	"github.com/genesysflow/go-genesys/providers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Renaming tasks.destroy to projects.update used to pass the boot and
// route:list, which listed both rows under the one name, and then 500 on
// the page that linked to projects.update. serve and route:list now
// refuse it.
func TestServeAndRouteListRefuseADuplicateRouteName(t *testing.T) {
	create := func() *Builder {
		return Configure(t.TempDir()).WithRouting(func(routing *Routing) {
			routing.Web(func(r *http.Router) {
				r.Put("/projects/{project}", func(*http.Context) error { return nil }).Name("projects.update")
				r.Delete("/tasks/{task}", func(*http.Context) error { return nil }).Name("projects.update")
			})
		})
	}

	_, err := providers.HTTPKernel(create().Create())
	require.Error(t, err)
	assert.Contains(t, err.Error(), `routes: http: route name "projects.update" is already PUT /projects/:project's`)

	app := create().Create()
	require.NoError(t, app.Boot())
	kernel := container.MustResolve[*console.Kernel](app)
	kernel.RootCommand().SetOut(io.Discard)
	kernel.RootCommand().SetErr(io.Discard)
	err = kernel.Handle([]string{"route:list"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `route name "projects.update" is already`)
}
