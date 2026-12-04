package http

import (
	"fmt"
	"strings"
	"time"

	"github.com/genesysflow/go-genesys/container"
	"github.com/genesysflow/go-genesys/urlsign"
)

// SignedURL is the absolute URL of a named route, signed with the
// application's key - Laravel's URL::signedRoute - for a link that must
// not be tampered with: an unsubscribe link, a download in an email.
//
//	link, err := router.SignedURL("newsletter.unsubscribe", map[string]any{"user": user.ID})
//
// The route is resolved as URLFor resolves it, so a name no route has,
// or a parameter left out, is an error. The link starts with app.url;
// the signature covers the route's path and query, which is what
// middleware.Signed checks, so a path prefix app.url carries for a proxy
// does not break it. Guard the route with middleware.Signed().
func (r *Router) SignedURL(name string, params ...map[string]any) (string, error) {
	return r.signedURL(name, 0, params...)
}

// TemporarySignedURL is SignedURL for a link that expires after ttl -
// Laravel's URL::temporarySignedRoute:
//
//	link, err := router.TemporarySignedURL("downloads.show", 24*time.Hour, map[string]any{"file": file.ID})
func (r *Router) TemporarySignedURL(name string, ttl time.Duration, params ...map[string]any) (string, error) {
	if ttl <= 0 {
		return "", fmt.Errorf("route %q: a temporary signed URL needs a positive lifetime, not %s", name, ttl)
	}
	return r.signedURL(name, ttl, params...)
}

// signedURL builds, signs and roots a named route's URL at app.url. Never
// at the request's Host header: the signature covers only the path and
// query, so a link rooted at a client-chosen host would be validly signed
// for it - a poisoned reset link.
func (r *Router) signedURL(name string, ttl time.Duration, params ...map[string]any) (string, error) {
	path, err := r.URLFor(name, params...)
	if err != nil {
		return "", err
	}
	if r.app == nil {
		return "", fmt.Errorf("route %q: no application to sign the URL with", name)
	}
	signer, err := container.Resolve[*urlsign.Signer](r.app)
	if err != nil || signer == nil {
		return "", fmt.Errorf("route %q: no URL signer - set APP_KEY (genesys key:generate) and register the EncryptionServiceProvider", name)
	}
	base := ""
	if cfg := r.app.GetConfig(); cfg != nil {
		base = cfg.GetString("app.url")
	}
	if base == "" {
		return "", fmt.Errorf("route %q: app.url is not set, and a signed link has to be absolute", name)
	}

	var signed string
	if ttl > 0 {
		signed, err = signer.SignTemporary(path, ttl)
	} else {
		signed, err = signer.Sign(path)
	}
	if err != nil {
		return "", err
	}
	return strings.TrimRight(base, "/") + signed, nil
}

// SignedURL is Router.SignedURL against the router that dispatched the
// request. The link is rooted at app.url, never at the request's Host
// header, which the client chooses.
func (c *Context) SignedURL(name string, params ...map[string]any) (string, error) {
	return c.signedURL(name, 0, params...)
}

// TemporarySignedURL is Router.TemporarySignedURL against the router
// that dispatched the request; see SignedURL.
func (c *Context) TemporarySignedURL(name string, ttl time.Duration, params ...map[string]any) (string, error) {
	if ttl <= 0 {
		return "", fmt.Errorf("route %q: a temporary signed URL needs a positive lifetime, not %s", name, ttl)
	}
	return c.signedURL(name, ttl, params...)
}

func (c *Context) signedURL(name string, ttl time.Duration, params ...map[string]any) (string, error) {
	router := c.router()
	if router == nil {
		return "", fmt.Errorf("route %q: no router available to resolve it", name)
	}
	return router.signedURL(name, ttl, params...)
}
