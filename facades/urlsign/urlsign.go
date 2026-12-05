// Package urlsign provides a static facade for the application's URL
// signer, keyed by APP_KEY. The EncryptionServiceProvider sets it, and
// binds the same *urlsign.Signer in the container:
//
//	signer := container.MustResolve[*urlsign.Signer](app)
//
// For a link to a named route, http.Router.SignedURL and
// TemporarySignedURL - and the route facade's - build the URL and sign
// it in one step.
package urlsign

import (
	"sync"
	"time"

	baseurlsign "github.com/genesysflow/go-genesys/urlsign"
)

var (
	instance *baseurlsign.Signer
	mu       sync.RWMutex
)

// SetInstance sets the signer instance.
// This is called during application bootstrap.
func SetInstance(signer *baseurlsign.Signer) {
	mu.Lock()
	defer mu.Unlock()
	instance = signer
}

// GetInstance returns the signer instance.
func GetInstance() *baseurlsign.Signer {
	mu.RLock()
	defer mu.RUnlock()
	return instance
}

func signer() *baseurlsign.Signer {
	mu.RLock()
	defer mu.RUnlock()
	if instance == nil {
		panic("urlsign: facade not initialised - set APP_KEY and register the EncryptionServiceProvider")
	}
	return instance
}

// Sign returns the URL with a signature appended.
func Sign(rawURL string) (string, error) {
	return signer().Sign(rawURL)
}

// SignTemporary returns a signed URL that expires after ttl.
func SignTemporary(rawURL string, ttl time.Duration) (string, error) {
	return signer().SignTemporary(rawURL, ttl)
}

// Verify reports whether the URL's signature is valid and unexpired.
func Verify(rawURL string) bool {
	return signer().Verify(rawURL)
}
