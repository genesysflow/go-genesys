package providers

import (
	"github.com/genesysflow/go-genesys/contracts"
	"github.com/genesysflow/go-genesys/crypt"
	"github.com/genesysflow/go-genesys/database"
	"github.com/genesysflow/go-genesys/env"
	facadecrypt "github.com/genesysflow/go-genesys/facades/crypt"
	facadeurlsign "github.com/genesysflow/go-genesys/facades/urlsign"
	"github.com/genesysflow/go-genesys/urlsign"
)

// EncryptionServiceProvider registers the application encrypter and URL
// signer, keyed by APP_KEY (config app.key falls back to the environment
// variable): *crypt.Encrypter and *urlsign.Signer in the container, and
// the crypt and urlsign facades.
type EncryptionServiceProvider struct {
	BaseProvider

	// Key optionally overrides the application key (mainly for tests).
	Key string
}

// Register registers the encryption services.
func (p *EncryptionServiceProvider) Register(app contracts.Application) error {
	p.app = app
	return nil
}

// Boot builds the encrypter once configuration is loaded.
func (p *EncryptionServiceProvider) Boot(app contracts.Application) error {
	key := p.Key
	if key == "" {
		key = app.GetConfig().GetString("app.key")
	}
	if key == "" {
		key = env.Get("APP_KEY")
	}
	if key == "" {
		// Leave the facade uninitialised; using it without a key panics
		// with instructions rather than failing every app at boot.
		return nil
	}

	encrypter, err := crypt.NewFromString(key)
	if err != nil {
		return err
	}
	app.InstanceType(encrypter)
	app.BindValue("encrypter", encrypter)
	facadecrypt.SetInstance(encrypter)
	database.SetEncrypter(encrypter) // powers `db:"...,encrypted"` casts

	// The URL signer, keyed by the same APP_KEY - what
	// urlsign.New(crypt.ParseKey(APP_KEY)) builds by hand. Signed links,
	// http.Router.SignedURL and middleware.Signed use it.
	raw, err := crypt.ParseKey(key)
	if err != nil {
		return err
	}
	signer := urlsign.New(raw)
	app.InstanceType(signer)
	facadeurlsign.SetInstance(signer)
	return nil
}

// Provides returns the services this provider registers.
func (p *EncryptionServiceProvider) Provides() []string {
	return []string{
		"encrypter",
	}
}
