package middleware

import (
	"fmt"

	"github.com/genesysflow/go-genesys/container"
	"github.com/genesysflow/go-genesys/contracts"
	"github.com/genesysflow/go-genesys/errors"
	"github.com/genesysflow/go-genesys/http"
	"github.com/genesysflow/go-genesys/internal/registration"
	"github.com/genesysflow/go-genesys/urlsign"
)

// ValidateSignature rejects requests whose URL signature is missing,
// invalid, or expired (403). Pair with urlsign.Signer for issuing links:
//
//	signer := urlsign.New(key)
//	kernel.GET("/unsubscribe", handler, middleware.ValidateSignature(key))
//
// Signed does the same with the application's own signer, keyed by
// APP_KEY, with no key to pass around.
func ValidateSignature(key []byte) http.MiddlewareFunc {
	return verifySignature(func(*http.Context) (*urlsign.Signer, error) { return urlsign.New(key), nil })
}

// Signed rejects requests whose URL signature is missing, invalid or
// expired (403), checking it with the application's signer - the one
// the EncryptionServiceProvider binds from APP_KEY, and that
// http.Router.SignedURL signs links with - Laravel's `signed` middleware:
//
//	r.Get("/unsubscribe/{user}", newsletter.Unsubscribe, middleware.Signed()).Name("newsletter.unsubscribe")
//
// An application without APP_KEY has no signer: a route file declaring
// the middleware stops the boot, rather than every request 500ing.
func Signed() http.MiddlewareFunc {
	registration.Defer(func(app contracts.Application) error {
		if _, err := signerFor(app); err != nil {
			return fmt.Errorf("middleware.Signed: %w", err)
		}
		return nil
	})
	signers := &resolved[*urlsign.Signer]{}
	return verifySignature(func(ctx *http.Context) (*urlsign.Signer, error) {
		return signers.get(ctx.App(), signerFor)
	})
}

func signerFor(app contracts.Application) (*urlsign.Signer, error) {
	signer, err := container.Resolve[*urlsign.Signer](app)
	if err != nil || signer == nil {
		return nil, fmt.Errorf("no URL signer - set APP_KEY (genesys key:generate) and register the EncryptionServiceProvider")
	}
	return signer, nil
}

func verifySignature(signerOf func(*http.Context) (*urlsign.Signer, error)) http.MiddlewareFunc {
	return func(ctx *http.Context, next func() error) error {
		signer, err := signerOf(ctx)
		if err != nil {
			return err
		}
		target := ctx.Path()
		if query := string(ctx.FiberCtx().Request().URI().QueryString()); query != "" {
			target += "?" + query
		}
		if !signer.Verify(target) {
			return errors.Forbidden("Invalid signature.")
		}
		return next()
	}
}
