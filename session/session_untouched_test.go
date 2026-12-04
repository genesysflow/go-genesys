package session_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/genesysflow/go-genesys/session"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// countingStorage is an in-memory fiber.Storage that counts its writes.
type countingStorage struct {
	mu   sync.Mutex
	data map[string][]byte
	sets int
}

func newCountingStorage() *countingStorage {
	return &countingStorage{data: map[string][]byte{}}
}

func (s *countingStorage) Get(key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data[key], nil
}
func (s *countingStorage) GetWithContext(_ context.Context, key string) ([]byte, error) {
	return s.Get(key)
}
func (s *countingStorage) Set(key string, val []byte, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sets++
	s.data[key] = append([]byte(nil), val...)
	return nil
}
func (s *countingStorage) SetWithContext(_ context.Context, key string, val []byte, exp time.Duration) error {
	return s.Set(key, val, exp)
}
func (s *countingStorage) Delete(key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data, key)
	return nil
}
func (s *countingStorage) DeleteWithContext(_ context.Context, key string) error {
	return s.Delete(key)
}
func (s *countingStorage) Reset() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data = map[string][]byte{}
	return nil
}
func (s *countingStorage) ResetWithContext(context.Context) error { return s.Reset() }
func (s *countingStorage) Close() error                           { return nil }

func (s *countingStorage) writes() (sets, held int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sets, len(s.data)
}

// sessionApp serves the session middleware over a counting store.
func sessionApp(t *testing.T) (*fiber.App, *countingStorage) {
	t.Helper()
	store := newCountingStorage()
	manager := session.NewManager(session.Config{
		CookieName:    "app_session",
		CustomStorage: store,
	})
	app := fiber.New()
	app.Use(manager.Middleware())
	app.Get("/up", func(c fiber.Ctx) error { return c.SendString("ok") })
	app.Get("/read", func(c fiber.Ctx) error {
		return c.SendString("user=" + session.GetFromContext(c).GetString("user"))
	})
	app.Get("/login", func(c fiber.Ctx) error {
		sess := session.GetFromContext(c)
		if err := sess.Regenerate(); err != nil {
			return err
		}
		require.NoError(t, sess.Set("user", "ada"))
		return c.SendString("in")
	})
	app.Get("/flash", func(c fiber.Ctx) error {
		require.NoError(t, session.GetFromContext(c).Flash("status", "saved"))
		return c.SendString("flashed")
	})
	app.Get("/regenerate", func(c fiber.Ctx) error {
		return session.GetFromContext(c).Regenerate()
	})
	return app, store
}

func get(t *testing.T, app *fiber.App, path string, cookies ...*http.Cookie) *http.Response {
	t.Helper()
	req := httptest.NewRequest("GET", path, nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 0})
	require.NoError(t, err)
	return resp
}

func sessionCookie(resp *http.Response) *http.Cookie {
	for _, c := range resp.Cookies() {
		if c.Name == "app_session" {
			return c
		}
	}
	return nil
}

// A request that arrives without a session and writes nothing to the one
// it is given - an API call, a health check, a page that only reads -
// gets no cookie, and stores nothing.
func TestAnUntouchedNewSessionIsNeitherStoredNorSent(t *testing.T) {
	app, store := sessionApp(t)

	for _, path := range []string{"/up", "/read", "/up"} {
		resp := get(t, app, path)
		assert.Nil(t, sessionCookie(resp), "%s must not set a session cookie", path)
		assert.Empty(t, resp.Header.Values("Set-Cookie"), path)
	}
	sets, held := store.writes()
	assert.Zero(t, sets, "nothing may be stored")
	assert.Zero(t, held)
}

// A write still stores the session and sends its cookie, and a request
// that comes back with it keeps it: read, written or not.
func TestAWrittenSessionIsStoredAndKept(t *testing.T) {
	app, store := sessionApp(t)

	login := get(t, app, "/login")
	cookie := sessionCookie(login)
	require.NotNil(t, cookie, "a session written to must be sent")
	sets, held := store.writes()
	assert.Equal(t, 1, sets)
	assert.Equal(t, 1, held)

	read := get(t, app, "/read", cookie)
	body := make([]byte, 64)
	n, _ := read.Body.Read(body)
	assert.Equal(t, "user=ada", string(body[:n]))
	// A session the request arrived with is saved as before, so its idle
	// timeout slides.
	assert.NotNil(t, sessionCookie(read))
}

// Flashing and regenerating are writes: each stores the session and sends
// its cookie, even on a request that arrived without one.
func TestFlashAndRegenerateStoreANewSession(t *testing.T) {
	for _, path := range []string{"/flash", "/regenerate"} {
		app, store := sessionApp(t)
		resp := get(t, app, path)
		assert.NotNil(t, sessionCookie(resp), path)
		sets, _ := store.writes()
		assert.Equal(t, 1, sets, path)
	}
}

// A cookie naming a session the store no longer holds is a new session
// too: reading it leaves nothing behind.
func TestAnExpiredSessionCookieThatIsOnlyReadStoresNothing(t *testing.T) {
	app, store := sessionApp(t)

	resp := get(t, app, "/read", &http.Cookie{Name: "app_session", Value: "gone"})
	assert.Nil(t, sessionCookie(resp))
	sets, held := store.writes()
	assert.Zero(t, sets)
	assert.Zero(t, held)
}
