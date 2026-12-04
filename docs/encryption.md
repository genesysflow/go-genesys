# Encryption & Signed URLs

## Application key

Everything cryptographic is keyed by `APP_KEY`:

```bash
genesys key:generate           # writes APP_KEY=base64:... to the project's .env
go run . key:generate --show   # the application's own command: print without writing
```

Register the provider so the facade is available:

```go
app.Register(&providers.EncryptionServiceProvider{})
```

## Encrypting values

AES-256-GCM authenticated encryption — tampered or truncated payloads are
rejected, never partially decrypted:

```go
import cryptfacade "github.com/genesysflow/go-genesys/facades/crypt"

payload, err := cryptfacade.EncryptString("secret value")
plain, err := cryptfacade.DecryptString(payload)
if errors.Is(err, crypt.ErrInvalidPayload) {
    // wrong key, tampering, or corruption
}
```

Direct use without the container:

```go
encrypter, err := crypt.NewFromString(os.Getenv("APP_KEY"))
```

## Signed URLs

Tamper-proof links (email verification, unsubscribe, downloads). With
`APP_KEY` set, the `EncryptionServiceProvider` binds a `*urlsign.Signer`
keyed by it - resolve it with `container.Resolve[*urlsign.Signer](app)`,
or use the `facades/urlsign` facade.

Sign a link to a **named route** and guard the route with
`middleware.Signed()`:

```go
r.Get("/newsletter/{user}/unsubscribe", newsletter.Unsubscribe, middleware.Signed()).
    Name("newsletter.unsubscribe")

// Absolute: app.url + the route's path + signature.
link, err := router.SignedURL("newsletter.unsubscribe", map[string]any{"user": user.ID})
// Expires after a day.
link, err := router.TemporarySignedURL("newsletter.unsubscribe", 24*time.Hour, map[string]any{"user": user.ID})
```

The same methods exist on `*http.Context` and on the `facades/route`
facade. The route is resolved as `URLFor` resolves it, so an unknown
name or a missing parameter is an error, and `genesys vet` reports a
literal one. `app.url` must be set: a signed link is always absolute,
and it is never rooted at the request's `Host` header - the signature
covers only the path and query, so a client-chosen host would carry a
valid signature. A path prefix in `app.url` (`https://example.test/shop/`)
is kept in the link but not signed, so it can be stripped by a proxy.

`middleware.Signed()` answers 403 to a missing, invalid or expired
signature before the handler runs. Without `APP_KEY` there is no signer,
and a route that declares `Signed()` stops the boot (`middleware.Signed:
no URL signer - set APP_KEY ...`) instead of failing every request.

### By hand

The signer can also be built from a key directly:

```go
key, _ := crypt.ParseKey(env.Require("APP_KEY"))
signer := urlsign.New(key)

link, err := signer.Sign("https://app.test/unsubscribe?user=42")
temp, err := signer.SignTemporary("https://app.test/download?f=1", 24*time.Hour)

ok := signer.Verify(incomingURL)

kernel.GET("/unsubscribe", Unsubscribe, middleware.ValidateSignature(key))
```

Signatures are HMAC-SHA256 over the path and canonically-ordered query
string, so parameter reordering does not break verification and parameter
tampering always does.
