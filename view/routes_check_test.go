package view_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/genesysflow/go-genesys/view"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func viewsIn(t *testing.T, files map[string]string) *view.Manager {
	t.Helper()
	root := t.TempDir()
	for path, content := range files {
		full := filepath.Join(root, filepath.FromSlash(path))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(content), 0o600))
	}
	return view.NewManager(view.Config{Path: root})
}

func TestRouteReferencesFindsLiteralNamesEverywhere(t *testing.T) {
	views := viewsIn(t, map[string]string{
		"home.html": `<a href="{{route "home"}}">home</a>
{{if .user}}<a href="{{route "profile" (dict "user" .user.ID)}}">me</a>{{else}}{{route "login"}}{{end}}
{{range .posts}}<a href="{{route "posts.show" (dict "post" .Slug) | print}}">{{.Title}}</a>{{end}}
{{with .tag}}{{print (route "tags.show" (dict "tag" .))}}{{end}}
{{route .dynamic}}`,
		"partials/nav.html": `{{define "nav"}}<a href="{{route "posts.index"}}">posts</a>{{end}}`,
	})

	refs, err := views.RouteReferences()
	require.NoError(t, err)

	var names []string
	for _, ref := range refs {
		names = append(names, ref.Route)
	}
	assert.ElementsMatch(t,
		[]string{"home", "profile", "login", "posts.show", "tags.show", "posts.index"},
		names, "a name computed at render time ({{route .dynamic}}) cannot be checked, and is not listed")
}

func TestCheckRoutesListsEveryUnknownNameAtOnce(t *testing.T) {
	views := viewsIn(t, map[string]string{
		"home.html":       `{{route "home"}} {{route "postz.index"}}`,
		"posts/show.html": `{{route "posts.edti" (dict "post" 1)}}`,
	})

	known := map[string]bool{"home": true, "posts.index": true, "posts.edit": true}
	err := views.CheckRoutes(func(name string) bool { return known[name] })
	require.Error(t, err)
	assert.Contains(t, err.Error(), `home: route "postz.index" is not defined`)
	assert.Contains(t, err.Error(), `posts.show: route "posts.edti" is not defined`)

	known["postz.index"], known["posts.edti"] = true, true
	assert.NoError(t, views.CheckRoutes(func(name string) bool { return known[name] }))
}

func TestCheckRoutesWithoutAViewsDirectoryHasNothingToCheck(t *testing.T) {
	views := view.NewManager(view.Config{Path: filepath.Join(t.TempDir(), "missing")})
	assert.NoError(t, views.CheckRoutes(func(string) bool { return false }))
}

func TestRouteHelperFailsTheRenderForAnUnknownRoute(t *testing.T) {
	views := viewsIn(t, map[string]string{"page.html": `<a href="{{route "nope"}}">x</a>`})

	// Without a resolver - no router, as in a queue worker - the link is
	// left empty and the page still renders.
	out, err := views.RenderString("page", nil)
	require.NoError(t, err)
	assert.Equal(t, `<a href="">x</a>`, out)

	// With one, the render stops with the resolver's reason.
	views.SetRouteResolver(func(name string, params ...map[string]any) (string, error) {
		return "", errors.New(`route "nope" is not defined`)
	})
	_, err = views.RenderString("page", nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `route "nope" is not defined`)
}

// Names needs none of the application's helpers, so a tool can list the
// views without starting the application.
func TestNamesListsViewsWithoutTheirHelpers(t *testing.T) {
	root := t.TempDir()
	write := func(path, content string) {
		full := filepath.Join(root, filepath.FromSlash(path))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(content), 0o600))
	}
	write("home.html", `{{csrf_field}} {{route "home"}}`)
	write("posts/show.gohtml", `{{define "post-card"}}{{.Title | upper}}{{end}}`)
	write("notes.txt", `not a view`)

	names, err := view.Names(root)
	require.NoError(t, err)
	assert.Equal(t, []string{"home", "post-card", "posts.show"}, names)
}
