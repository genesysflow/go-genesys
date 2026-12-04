package http

import "fmt"

// URLFor generates the URL of a named route from a handler, checked the
// way Router.URLFor checks it: a name no route carries, and a required
// parameter the params leave out, are errors rather than a broken link.
//
//	target, err := ctx.URLFor("posts.show", map[string]any{"slug": post.Slug})
//
// The route table is the one that dispatched the request.
func (c *Context) URLFor(name string, params ...map[string]any) (string, error) {
	router := c.router()
	if router == nil {
		return "", fmt.Errorf("route %q: no router available to resolve it", name)
	}
	return router.URLFor(name, params...)
}
