package http

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func noopHandler(*Context) error { return nil }

// Two routes under one name used to register, list twice in route:list,
// and then send URLFor to whichever was named last - a 500 when that
// one needed other parameters.
func TestRouteNameUsedTwicePanics(t *testing.T) {
	router := NewRouter(&mockApplication{}, newTestApp())
	router.Put("/projects/{project}", noopHandler).Name("projects.update")

	assert.PanicsWithError(t,
		`http: route name "projects.update" is already PUT /projects/:project's; DELETE /tasks/:task cannot have it too`,
		func() { router.Delete("/tasks/{task}", noopHandler).Name("projects.update") })
}

// The check sees every group: the name table is shared by groups,
// registrar groups and domain groups alike.
func TestRouteNameUsedTwiceAcrossGroupsPanics(t *testing.T) {
	router := NewRouter(&mockApplication{}, newTestApp())
	router.Name("admin.").Group(func(r *Router) {
		r.Get("/users", noopHandler).Name("users")
	})
	router.Domain("{account}.example.com", func(r *Router) {
		assert.Panics(t, func() { r.Get("/members", noopHandler).Name("admin.users") })
	})
}

// A web resource and an API resource of the same name collide - the API
// group adds a path prefix, not a name prefix - unless one of them is
// given a name prefix of its own.
func TestResourcesOfTheSameNameCollideWithoutANamePrefix(t *testing.T) {
	router := NewRouter(&mockApplication{}, newTestApp())
	router.Resource("posts", &recordingController{})
	assert.Panics(t, func() {
		router.Prefix("/api").Group(func(r *Router) { r.APIResource("posts", &recordingController{}) })
	})

	router = NewRouter(&mockApplication{}, newTestApp())
	router.Resource("posts", &recordingController{})
	require.NotPanics(t, func() {
		router.Prefix("/api").Name("api.").Group(func(r *Router) { r.APIResourceParam("posts", "post", &recordingController{}) })
	})
	assert.Equal(t, "/api/posts/:post", router.NamedRoute("api.posts.update").GetPath())
	assert.Equal(t, "/posts/:id", router.NamedRoute("posts.update").GetPath())
}

// A resource's own names - update and update.patch among them - do not
// collide with each other.
func TestResourceNamesDoNotCollideWithThemselves(t *testing.T) {
	router := NewRouter(&mockApplication{}, newTestApp())
	require.NotPanics(t, func() {
		router.ResourceParam("projects", "project", &recordingController{})
		router.ResourceParam("tasks", "task", &recordingController{})
	})
}

// Renaming a route frees its old name, and naming it again with the same
// name is not a collision.
func TestRenamingARouteFreesItsOldName(t *testing.T) {
	router := NewRouter(&mockApplication{}, newTestApp())
	route := router.Get("/a", noopHandler).Name("first")
	route.Name("second").Name("second")
	assert.Nil(t, router.NamedRoute("first"))
	assert.Same(t, route, router.NamedRoute("second"))
	require.NotPanics(t, func() { router.Get("/b", noopHandler).Name("first") })
}
