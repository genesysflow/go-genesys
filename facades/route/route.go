// Package route provides a static facade for URL generation from named
// routes.
package route

import (
	"sync"
	"time"

	"github.com/genesysflow/go-genesys/http"
)

var (
	instance *http.Router
	mu       sync.RWMutex
)

// SetInstance sets the router instance.
// This is called during application bootstrap.
func SetInstance(router *http.Router) {
	mu.Lock()
	defer mu.Unlock()
	instance = router
}

// GetInstance returns the router instance.
func GetInstance() *http.Router {
	mu.RLock()
	defer mu.RUnlock()
	return instance
}

func router() *http.Router {
	mu.RLock()
	defer mu.RUnlock()
	if instance == nil {
		panic("route: facade not initialised - register the RouteServiceProvider")
	}
	return instance
}

// URL generates a URL for a named route:
//
//	route.URL("users.show", map[string]any{"id": 42})
//
// It does not check what it is given: a name no route carries produces
// "", and a parameter left out stays in the path as ":id". Prefer URLFor,
// which reports both.
func URL(name string, params ...map[string]any) string {
	return router().URL(name, params...)
}

// URLFor generates a URL for a named route, reporting a name no route
// carries, or a required parameter the params leave out, as an error
// rather than producing a broken link:
//
//	link, err := route.URLFor("users.show", map[string]any{"id": 42})
//
// In a handler, ctx.URLFor does the same against the router that
// dispatched the request.
func URLFor(name string, params ...map[string]any) (string, error) {
	return router().URLFor(name, params...)
}

// SignedURL is the absolute, signed URL of a named route; see
// http.Router.SignedURL.
func SignedURL(name string, params ...map[string]any) (string, error) {
	return router().SignedURL(name, params...)
}

// TemporarySignedURL is the absolute, signed URL of a named route that
// expires after ttl; see http.Router.TemporarySignedURL.
func TemporarySignedURL(name string, ttl time.Duration, params ...map[string]any) (string, error) {
	return router().TemporarySignedURL(name, ttl, params...)
}

// Has reports whether a named route exists.
func Has(name string) bool {
	return router().NamedRoute(name) != nil
}
