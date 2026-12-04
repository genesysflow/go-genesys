package genesys

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/genesysflow/go-genesys/container"
	facaderoute "github.com/genesysflow/go-genesys/facades/route"
	facadeurlsign "github.com/genesysflow/go-genesys/facades/urlsign"
	"github.com/genesysflow/go-genesys/http"
	httpmw "github.com/genesysflow/go-genesys/http/middleware"
	"github.com/genesysflow/go-genesys/providers"
	"github.com/genesysflow/go-genesys/urlsign"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const signingKey = "base64:dGVzdGluZy1rZXktMzItYnl0ZXMtbG9uZy0xMjM0NTY="

func signedApp(t *testing.T, appURL string) (*http.Kernel, *http.Router) {
	t.Helper()
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "config"), 0o755))
	if appURL != "" {
		require.NoError(t, os.WriteFile(filepath.Join(root, "config", "app.yaml"),
			[]byte("url: "+appURL+"\n"), 0o600))
	}

	app := Configure(root).WithRouting(func(routing *Routing) {
		routing.Web(func(r *http.Router) {
			r.Get("/newsletter/{user}/unsubscribe", func(ctx *http.Context) error {
				return ctx.String("unsubscribed " + ctx.Param("user"))
			}, httpmw.Signed()).Name("newsletter.unsubscribe")
			r.Get("/link", func(ctx *http.Context) error {
				link, err := ctx.SignedURL("newsletter.unsubscribe", map[string]any{"user": 5})
				if err != nil {
					return err
				}
				return ctx.String(link)
			})
		})
	}).Create()
	kernel, err := providers.HTTPKernel(app)
	require.NoError(t, err)
	t.Cleanup(func() { _ = app.Terminate() })
	return kernel, kernel.Router()
}

// The path and query of an absolute link, as the server sees them.
func pathOf(t *testing.T, link, prefix string) string {
	t.Helper()
	parsed, err := url.Parse(link)
	require.NoError(t, err)
	path := strings.TrimPrefix(parsed.Path, prefix)
	if parsed.RawQuery != "" {
		path += "?" + parsed.RawQuery
	}
	return path
}

// An unsubscribe link used to mean urlsign.New(crypt.ParseKey(APP_KEY))
// by hand, URLFor, the host glued on, and ValidateSignature(key) with the
// same key passed around. The application now binds the signer and signs
// a named route's absolute URL itself; middleware.Signed checks it.
func TestSignedURLsRoundTripThroughSigned(t *testing.T) {
	t.Setenv("APP_KEY", signingKey)
	kernel, router := signedApp(t, "https://shop.test/")

	link, err := router.SignedURL("newsletter.unsubscribe", map[string]any{"user": 42})
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(link, "https://shop.test/newsletter/42/unsubscribe?signature="), link)

	ok := request(t, kernel, "GET", pathOf(t, link, ""), nil)
	assert.Equal(t, 200, ok.status, ok.body)
	assert.Equal(t, "unsubscribed 42", ok.body)

	tampered := request(t, kernel, "GET", strings.Replace(pathOf(t, link, ""), "/42/", "/43/", 1), nil)
	assert.Equal(t, 403, tampered.status)
	unsigned := request(t, kernel, "GET", "/newsletter/42/unsubscribe", nil)
	assert.Equal(t, 403, unsigned.status)

	temporary, err := router.TemporarySignedURL("newsletter.unsubscribe", time.Hour, map[string]any{"user": 42})
	require.NoError(t, err)
	assert.Contains(t, temporary, "expires=")
	assert.Equal(t, 200, request(t, kernel, "GET", pathOf(t, temporary, ""), nil).status)

	_, err = router.TemporarySignedURL("newsletter.unsubscribe", 0, map[string]any{"user": 42})
	assert.Error(t, err)
	_, err = router.SignedURL("newsletter.unsubscrbe", map[string]any{"user": 42})
	assert.Error(t, err)

	// The facade and the container hold the one signer.
	facadeLink, err := facaderoute.SignedURL("newsletter.unsubscribe", map[string]any{"user": 42})
	require.NoError(t, err)
	assert.Equal(t, link, facadeLink)
	assert.True(t, facadeurlsign.Verify(pathOf(t, link, "")))

	// A handler signs against the router that dispatched it.
	fromHandler := request(t, kernel, "GET", "/link", nil)
	require.Equal(t, 200, fromHandler.status, fromHandler.body)
	assert.True(t, strings.HasPrefix(fromHandler.body, "https://shop.test/newsletter/5/unsubscribe?signature="), fromHandler.body)
	assert.Equal(t, 200, request(t, kernel, "GET", pathOf(t, fromHandler.body, ""), nil).status)
}

// app.url with a path prefix a proxy strips: the link carries it, and
// the signature covers only what the application is asked for.
func TestSignedURLsKeepAppURLsPathPrefix(t *testing.T) {
	t.Setenv("APP_KEY", signingKey)
	kernel, router := signedApp(t, "https://example.test/shop/")

	link, err := router.SignedURL("newsletter.unsubscribe", map[string]any{"user": 7})
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(link, "https://example.test/shop/newsletter/7/unsubscribe?"), link)
	assert.Equal(t, 200, request(t, kernel, "GET", pathOf(t, link, "/shop"), nil).status)
}

// A link signed in a handler is rooted at app.url, never at the Host
// header the client sent: the signature does not cover the host, so a
// forged one would carry a valid signature.
func TestSignedURLsAreNeverRootedAtTheRequestsHost(t *testing.T) {
	t.Setenv("APP_KEY", signingKey)
	kernel, _ := signedApp(t, "")
	link := request(t, kernel, "GET", "/link", nil, "Host", "evil.test")
	assert.Equal(t, 500, link.status)
	assert.NotContains(t, link.body, "evil.test")
}

// Without APP_KEY there is nothing to sign or check with: a route that
// declares middleware.Signed stops the boot, instead of 500ing on every
// request.
func TestSignedWithoutAnAppKeyStopsTheBoot(t *testing.T) {
	t.Setenv("APP_KEY", "")
	app := Configure(t.TempDir()).WithRouting(func(routing *Routing) {
		routing.Web(func(r *http.Router) {
			r.Get("/download", func(*http.Context) error { return nil }, httpmw.Signed())
		})
	}).Create()
	_, err := providers.HTTPKernel(app)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "middleware.Signed: no URL signer - set APP_KEY")
	_, err = container.Resolve[*urlsign.Signer](app)
	assert.Error(t, err)
}
