// Package session provides session management using Fiber's session middleware.
package session

import (
	"encoding/gob"
	"strings"
	"sync"
	"time"

	"github.com/genesysflow/go-genesys/clock"
	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/extractors"
	"github.com/gofiber/fiber/v3/middleware/session"
)

func init() {
	// Flash data and old input are stored as maps; register them so
	// serializing storages (file, database) can encode session payloads.
	gob.Register(map[string]any{})
	gob.Register([]any{})
}

// Session wraps Fiber's session with Laravel-like API.
type Session struct {
	store *session.Session
	sess  *session.Store
	// The flash maps are nil until something is flashed: most requests
	// flash nothing, and a nil map reads as empty.
	oldFlash  map[string]any // flashed on the previous request; visible now, gone after Save
	newFlash  map[string]any // flashed on this request; visible now and next request
	mu        sync.RWMutex
	createdAt time.Time
	// dirty records a write this request: a Set, Forget, Flash,
	// Regenerate and the like.
	dirty bool
	// fresh records that the request arrived with no session - no cookie,
	// or one naming a session the store no longer holds.
	fresh bool
}

// Manager manages sessions.
type Manager struct {
	store   *session.Store
	config  Config
	drivers map[string]Driver
}

// Config holds session configuration.
type Config struct {
	// Expiration is the session expiration time.
	Expiration time.Duration

	// CookieName is the name of the session cookie.
	CookieName string

	// CookiePath is the path of the session cookie.
	CookiePath string

	// CookieDomain is the domain of the session cookie.
	CookieDomain string

	// CookieSecure indicates if the cookie should only be sent over HTTPS.
	CookieSecure bool

	// CookieHTTPOnly indicates if the cookie should be HTTP only.
	CookieHTTPOnly bool

	// CookieSameSite controls the SameSite attribute.
	CookieSameSite string

	// KeyLookup is the key lookup format (e.g., "cookie:session_id").
	KeyLookup string

	// Storage is the storage driver name: memory, file, or database.
	Storage string

	// Path is the directory for the file storage driver
	// (default "storage/sessions").
	Path string

	// Table is the table name for the database storage driver
	// (default "sessions").
	Table string

	// CustomStorage overrides the driver selection with an explicit
	// fiber.Storage implementation (used for the database driver, which
	// needs a live connection).
	CustomStorage fiber.Storage
}

// DefaultConfig returns the default session configuration.
//
// CookieSecure defaults to true. A session cookie sent over plaintext HTTP is
// readable by anyone on the network path and replayable as a full account
// takeover, so the secure attribute is the safe default and insecure transport
// is the thing that must be opted into. Local development over http:// needs
// `session.secure: false` in config; production should never set it.
func DefaultConfig() Config {
	return Config{
		Expiration:     24 * time.Hour,
		CookieName:     "genesys_session",
		CookiePath:     "/",
		CookieSecure:   true,
		CookieHTTPOnly: true,
		CookieSameSite: "Lax",
		KeyLookup:      "cookie:genesys_session",
		Storage:        "memory",
	}
}

// Config returns the manager's configuration, so a caller can see what
// it resolved to - which store, which cookie, which directory.
func (m *Manager) Config() Config {
	return m.config
}

// NewManager creates a new session manager.
func NewManager(config ...Config) *Manager {
	cfg := DefaultConfig()
	if len(config) > 0 {
		cfg = config[0]
	}

	if cfg.CookieName != "" {
		cfg.KeyLookup = "cookie:" + cfg.CookieName
	}

	// Unset fields keep the defaults Fiber v2 gave them: a 24 hour
	// lifetime (v3 would use 30 minutes) and the "session_id" cookie.
	expiration := cfg.Expiration
	if expiration <= 0 {
		expiration = 24 * time.Hour
	}
	keyLookup := cfg.KeyLookup
	if keyLookup == "" {
		keyLookup = "cookie:session_id"
	}

	fiberConfig := session.Config{
		IdleTimeout:    expiration,
		CookiePath:     cfg.CookiePath,
		CookieDomain:   cfg.CookieDomain,
		CookieSecure:   cfg.CookieSecure,
		CookieHTTPOnly: cfg.CookieHTTPOnly,
		CookieSameSite: cfg.CookieSameSite,
		Extractor:      extractorFor(keyLookup),
	}

	if cfg.CustomStorage != nil {
		fiberConfig.Storage = cfg.CustomStorage
	} else if cfg.Storage == "file" {
		path := cfg.Path
		if path == "" {
			path = "storage/sessions"
		}
		if storage, err := NewFileStorage(path); err == nil {
			fiberConfig.Storage = storage
		}
	}
	// "memory" (and unknown drivers) use Fiber's in-memory default.

	if fiberConfig.Storage != nil {
		// A persistent store may still hold sessions written by Fiber v2 or
		// under the bare id that Fiber used before v3.7.0.
		fiberConfig.Storage = &legacyPayloadStorage{Storage: fiberConfig.Storage}
	}

	store := session.NewStore(fiberConfig)

	return &Manager{
		store:   store,
		config:  cfg,
		drivers: make(map[string]Driver),
	}
}

// Store returns the underlying Fiber session store.
func (m *Manager) Store() *session.Store {
	return m.store
}

// extractorFor maps a "source:name" key lookup onto a Fiber extractor. A
// lookup without a known source is read as a cookie name.
func extractorFor(keyLookup string) extractors.Extractor {
	source, name, found := strings.Cut(keyLookup, ":")
	if !found {
		return extractors.FromCookie(keyLookup)
	}
	switch source {
	case "header":
		return extractors.FromHeader(name)
	case "query":
		return extractors.FromQuery(name)
	case "form":
		return extractors.FromForm(name)
	case "param":
		return extractors.FromParam(name)
	default:
		return extractors.FromCookie(name)
	}
}

// Get retrieves or creates a session for the given Fiber context.
//
// The Fiber session is not released back to Fiber's pool: the returned
// Session is handed to user code (guards, ctx.Session()) and may outlive
// the request, and a pooled session reused under it would serve another
// request's data.
func (m *Manager) Get(c fiber.Ctx) (*Session, error) {
	sess, err := m.store.Get(c)
	if err != nil {
		return nil, err
	}

	s := &Session{
		store:     sess,
		sess:      m.store,
		createdAt: clock.Now(),
		fresh:     sess.Fresh(),
	}

	// Data flashed on the previous request is visible for this request only.
	if flashData := sess.Get("_flash"); flashData != nil {
		if fm, ok := flashData.(map[string]any); ok {
			s.oldFlash = fm
		}
	}

	return s, nil
}

// Middleware returns Fiber middleware for session handling.
func (m *Manager) Middleware() fiber.Handler {
	return func(c fiber.Ctx) error {
		sess, err := m.Get(c)
		if err != nil {
			return err
		}

		// Store session in locals
		c.Locals("session", sess)

		// Continue to next handler
		handlerErr := c.Next()

		// A request that arrived without a session and wrote nothing to
		// the one it was given leaves nothing behind: no row in the store,
		// no cookie. An API call or a health check would otherwise set a
		// fresh cookie, and store a fresh empty session, every time.
		if sess.untouched() {
			return handlerErr
		}

		// The session is saved whatever the handler returned. A handler
		// that fails still needs what it wrote to survive: a validation
		// failure flashes its errors and old input on the way out, and
		// dropping them here would land the user on a form with an empty
		// error bag.
		if saveErr := sess.Save(); saveErr != nil && handlerErr == nil {
			return saveErr
		}

		return handlerErr
	}
}

// ID returns the session ID. It is read from the underlying session
// rather than remembered from when the session was loaded, so it still
// answers correctly after Regenerate - which is exactly when a caller
// recording the ID (an audit trail of logins, say) asks for it.
func (s *Session) ID() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.store.ID()
}

// Regenerate regenerates the session ID.
func (s *Session) Regenerate() error {
	s.mu.Lock()
	s.dirty = true
	s.mu.Unlock()
	return s.store.Regenerate()
}

// untouched reports whether the session is one the request arrived
// without and has not written to, which there is no reason to store or
// to send a cookie for.
func (s *Session) untouched() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.fresh && !s.dirty
}

// Get retrieves a value from the session. Flash data (from this request or
// the previous one) takes precedence over persistent data.
func (s *Session) Get(key string) any {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if val, ok := s.newFlash[key]; ok {
		return val
	}
	if val, ok := s.oldFlash[key]; ok {
		return val
	}

	return s.store.Get(key)
}

// GetString retrieves a string value from the session.
func (s *Session) GetString(key string) string {
	val := s.Get(key)
	if val == nil {
		return ""
	}
	if str, ok := val.(string); ok {
		return str
	}
	return ""
}

// GetInt retrieves an integer value from the session.
func (s *Session) GetInt(key string) int {
	val := s.Get(key)
	if val == nil {
		return 0
	}
	if i, ok := val.(int); ok {
		return i
	}
	return 0
}

// GetBool retrieves a boolean value from the session.
func (s *Session) GetBool(key string) bool {
	val := s.Get(key)
	if val == nil {
		return false
	}
	if b, ok := val.(bool); ok {
		return b
	}
	return false
}

// Set stores a value in the session.
func (s *Session) Set(key string, value any) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.store.Set(key, value)
	s.dirty = true
	return nil
}

// Has checks if a key exists in the session.
func (s *Session) Has(key string) bool {
	return s.Get(key) != nil
}

// Pull retrieves and removes a value from the session.
func (s *Session) Pull(key string) any {
	s.mu.Lock()
	defer s.mu.Unlock()

	val := s.store.Get(key)
	s.store.Delete(key)
	s.dirty = true
	return val
}

// Forget removes a value from the session.
func (s *Session) Forget(key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.store.Delete(key)
	s.dirty = true
	return nil
}

// Flush removes all values from the session.
func (s *Session) Flush() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, key := range s.store.Keys() {
		s.store.Delete(key)
	}
	s.oldFlash = nil
	s.newFlash = nil
	s.dirty = true
	return nil
}

// Flash stores a value visible for the rest of this request and the next
// request only.
func (s *Session) Flash(key string, value any) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.flashMap()[key] = value
	s.dirty = true
	return nil
}

// Keep extends specific flash data from the previous request for one more
// request.
func (s *Session) Keep(keys ...string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, key := range keys {
		if val, ok := s.oldFlash[key]; ok {
			s.flashMap()[key] = val
		}
	}
	s.dirty = true
	return nil
}

// Reflash extends all flash data from the previous request for one more
// request.
func (s *Session) Reflash() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	for key, val := range s.oldFlash {
		if _, exists := s.newFlash[key]; !exists {
			s.flashMap()[key] = val
		}
	}
	s.dirty = true
	return nil
}

// FlashInput flashes request input for the next request (repopulating forms
// after a validation redirect).
func (s *Session) FlashInput(input map[string]any) error {
	return s.Flash("_old_input", input)
}

// Old returns a previously flashed input value, or the default when absent.
func (s *Session) Old(key string, defaultValue ...string) string {
	if input, ok := s.Get("_old_input").(map[string]any); ok {
		if value, ok := input[key]; ok {
			if str, ok := value.(string); ok {
				return str
			}
		}
	}
	if len(defaultValue) > 0 {
		return defaultValue[0]
	}
	return ""
}

// HasOld reports whether input was flashed for a specific key.
//
// Answered by key rather than by comparing the value against a sentinel,
// so a flashed empty string is still input and no real value can be
// mistaken for absence.
func (s *Session) HasOld(key string) bool {
	input, ok := s.Get("_old_input").(map[string]any)
	if !ok {
		return false
	}
	_, present := input[key]
	return present
}

// HasOldInput reports whether any input was flashed on the previous request.
func (s *Session) HasOldInput() bool {
	_, ok := s.Get("_old_input").(map[string]any)
	return ok
}

// All returns all session data.
func (s *Session) All() map[string]any {
	s.mu.RLock()
	defer s.mu.RUnlock()

	data := make(map[string]any)
	for _, key := range s.store.Keys() {
		if name, ok := key.(string); ok {
			data[name] = s.store.Get(name)
		}
	}
	return data
}

// Save saves the session.
func (s *Session) Save() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Only data flashed this request survives into the next one; the
	// previous request's flash data ages out here.
	//
	// The delete is conditional because it is not free: it marks the
	// session dirty, and a dirty session is re-encoded on save instead of
	// having its stored snapshot written back. Deleting a key that was
	// never there turned every request - for nearly every session, which
	// carries no flash - into a full re-encode.
	if len(s.newFlash) > 0 {
		s.store.Set("_flash", s.newFlash)
	} else if s.store.Get("_flash") != nil {
		s.store.Delete("_flash")
	}
	s.oldFlash = nil
	s.newFlash = nil

	return s.store.Save()
}

// flashMap returns the map of data flashed this request, creating it on
// first use. The caller holds the write lock.
func (s *Session) flashMap() map[string]any {
	if s.newFlash == nil {
		s.newFlash = make(map[string]any)
	}
	return s.newFlash
}

// Destroy destroys the session.
func (s *Session) Destroy() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.dirty = true

	return s.store.Destroy()
}

// CreatedAt returns when the session was created.
func (s *Session) CreatedAt() time.Time {
	return s.createdAt
}

// LastActivity returns the last activity time.
func (s *Session) LastActivity() time.Time {
	// For now, return current time
	// A full implementation would track this
	return clock.Now()
}

// Driver is the interface for session storage drivers.
type Driver interface {
	// Get retrieves session data.
	Get(id string) (map[string]any, error)

	// Set stores session data.
	Set(id string, data map[string]any, expiration time.Duration) error

	// Delete removes session data.
	Delete(id string) error

	// Clear removes all sessions.
	Clear() error
}

// GetFromContext retrieves the session from Fiber context.
func GetFromContext(c fiber.Ctx) *Session {
	sess := c.Locals("session")
	if sess == nil {
		return nil
	}
	return sess.(*Session)
}
