package session_test

import (
	"bytes"
	"context"
	"encoding/gob"
	"errors"
	"io"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/genesysflow/go-genesys/session"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A session written by Fiber v2 is a gob map[string]any, which v3 cannot
// decode. It must still load after the upgrade, not fail every request
// that carries its cookie.
func TestSessionWrittenByFiberV2StillLoads(t *testing.T) {
	for name, storage := range legacyStorages(t) {
		t.Run(name, func(t *testing.T) {
			var payload bytes.Buffer
			legacy := map[string]any{
				"user_id": 42,
				"_flash":  map[string]any{"status": "Saved."},
			}
			require.NoError(t, gob.NewEncoder(&payload).Encode(&legacy))
			require.NoError(t, storage.Set("v2-session", payload.Bytes(), time.Hour))

			manager := session.NewManager(session.Config{
				CookieName:    "sid",
				CustomStorage: storage,
			})
			app := fiber.New()
			app.Use(manager.Middleware())
			app.Get("/", func(c fiber.Ctx) error {
				sess := session.GetFromContext(c)
				assert.Equal(t, "v2-session", sess.ID())
				assert.Equal(t, "Saved.", sess.GetString("status"))
				return c.SendString(strconv.Itoa(sess.GetInt("user_id")))
			})

			req := httptest.NewRequest("GET", "/", nil)
			req.Header.Set("Cookie", "sid=v2-session")
			resp, err := app.Test(req, fiber.TestConfig{Timeout: 0})
			require.NoError(t, err)
			body, _ := io.ReadAll(resp.Body)
			assert.Equal(t, 200, resp.StatusCode)
			assert.Equal(t, "42", string(body))
		})
	}
}

// legacyRequest serves one request carrying the sid cookie through the
// session middleware and returns the response body.
func legacyRequest(t *testing.T, storage fiber.Storage, sid string, handler fiber.Handler) string {
	t.Helper()
	manager := session.NewManager(session.Config{
		CookieName:    "sid",
		CustomStorage: storage,
	})
	app := fiber.New()
	app.Use(manager.Middleware())
	app.Get("/", handler)

	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("Cookie", "sid="+sid)
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 0})
	require.NoError(t, err)
	body, _ := io.ReadAll(resp.Body)
	require.Equal(t, 200, resp.StatusCode, string(body))
	return string(body)
}

func encodeV3Payload(t *testing.T, values map[any]any) []byte {
	t.Helper()
	var payload bytes.Buffer
	require.NoError(t, gob.NewEncoder(&payload).Encode(&values))
	return payload.Bytes()
}

// Fiber before v3.7.0 kept a session under its bare id; v3.7.0 looks for
// "session:" + id. A session saved by the earlier release must still load,
// and move to the new key on its next save.
func TestSessionStoredUnderBareIDStillLoads(t *testing.T) {
	for name, storage := range legacyStorages(t) {
		t.Run(name, func(t *testing.T) {
			payload := encodeV3Payload(t, map[any]any{"user_id": 42})
			require.NoError(t, storage.Set("old-session", payload, time.Hour))

			body := legacyRequest(t, storage, "old-session", func(c fiber.Ctx) error {
				sess := session.GetFromContext(c)
				assert.Equal(t, "old-session", sess.ID())
				return c.SendString(strconv.Itoa(sess.GetInt("user_id")))
			})
			assert.Equal(t, "42", body)

			moved, err := storage.Get("session:old-session")
			require.NoError(t, err)
			assert.NotNil(t, moved, "the save should store the session under the new key")
			old, err := storage.Get("old-session")
			require.NoError(t, err)
			assert.Nil(t, old, "the save should retire the bare entry")

			// Losing the new key (eviction, a shorter lifetime) must not
			// bring the pre-upgrade snapshot back.
			require.NoError(t, storage.Delete("session:old-session"))
			body = legacyRequest(t, storage, "old-session", func(c fiber.Ctx) error {
				return c.SendString(strconv.Itoa(session.GetFromContext(c).GetInt("user_id")))
			})
			assert.Equal(t, "0", body)
		})
	}
}

// Destroying a session loaded from its bare id must remove that entry too,
// or the next request would load it back through the fallback.
func TestDestroyedBareIDSessionStaysGone(t *testing.T) {
	for name, storage := range legacyStorages(t) {
		t.Run(name, func(t *testing.T) {
			payload := encodeV3Payload(t, map[any]any{"user_id": 42})
			require.NoError(t, storage.Set("old-session", payload, time.Hour))

			legacyRequest(t, storage, "old-session", func(c fiber.Ctx) error {
				return session.GetFromContext(c).Destroy()
			})

			value, err := storage.Get("old-session")
			require.NoError(t, err)
			assert.Nil(t, value, "the bare entry should be deleted with the session")

			body := legacyRequest(t, storage, "old-session", func(c fiber.Ctx) error {
				return c.SendString(strconv.Itoa(session.GetFromContext(c).GetInt("user_id")))
			})
			assert.Equal(t, "0", body, "the destroyed session's data must not come back")
		})
	}
}

// A storage shared with other middleware holds entries under bare keys that
// are not sessions. A cookie naming one must neither load nor delete it.
func TestBareIDEntryThatIsNotASessionIsIgnored(t *testing.T) {
	for name, storage := range legacyStorages(t) {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, storage.Set("limiter-entry", []byte("not a session"), time.Hour))

			legacyRequest(t, storage, "limiter-entry", func(c fiber.Ctx) error {
				sess := session.GetFromContext(c)
				assert.NotEqual(t, "limiter-entry", sess.ID())
				return sess.Destroy()
			})

			value, err := storage.Get("limiter-entry")
			require.NoError(t, err)
			assert.Equal(t, []byte("not a session"), value)
		})
	}
}

// The cookie "session:<id>" makes the store ask for "session:session:<id>".
// The fallback must not strip one prefix and land on the live entry of
// session <id>, or the request would clone that session under a key that
// destroying <id> leaves behind.
func TestPrefixedCookieDoesNotReachALiveSession(t *testing.T) {
	for name, storage := range legacyStorages(t) {
		t.Run(name, func(t *testing.T) {
			payload := encodeV3Payload(t, map[any]any{"user_id": 42})
			require.NoError(t, storage.Set("session:live", payload, time.Hour))

			body := legacyRequest(t, storage, "session:live", func(c fiber.Ctx) error {
				sess := session.GetFromContext(c)
				assert.NotEqual(t, "session:live", sess.ID())
				return c.SendString(strconv.Itoa(sess.GetInt("user_id")))
			})
			assert.Equal(t, "0", body)

			clone, err := storage.Get("session:session:live")
			require.NoError(t, err)
			assert.Nil(t, clone)
		})
	}
}

// legacyStorages is every persistent storage the session manager wraps.
func legacyStorages(t *testing.T) map[string]fiber.Storage {
	t.Helper()
	all := storages(t)
	all["redis"], _ = newRedisStorage(t)
	return all
}

// failingDelete is a storage whose deletes of one key fail.
type failingDelete struct {
	fiber.Storage
	key string
}

func (f *failingDelete) Delete(key string) error {
	return f.DeleteWithContext(context.Background(), key)
}

func (f *failingDelete) DeleteWithContext(ctx context.Context, key string) error {
	if key == f.key {
		return errors.New("storage unavailable")
	}
	return f.Storage.DeleteWithContext(ctx, key)
}

// When deleting the bare entry fails, the current entry must survive:
// deleting it first would leave only the older copy for the fallback to
// load back.
func TestFailedLegacyDeleteKeepsCurrentSession(t *testing.T) {
	for name, storage := range legacyStorages(t) {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, storage.Set("old-session", encodeV3Payload(t, map[any]any{"user_id": 1}), time.Hour))
			require.NoError(t, storage.Set("session:old-session", encodeV3Payload(t, map[any]any{"user_id": 2}), time.Hour))

			manager := session.NewManager(session.Config{
				CookieName:    "sid",
				CustomStorage: &failingDelete{Storage: storage, key: "old-session"},
			})
			require.Error(t, manager.Store().Delete(context.Background(), "old-session"))

			current, err := storage.Get("session:old-session")
			require.NoError(t, err)
			assert.NotNil(t, current, "the current entry should outlive a failed legacy delete")
		})
	}
}

// A save that stores the session but cannot retire its bare entry must say
// so, and retry on the next save, rather than report a finished move.
func TestFailedRetireIsReportedAndRetried(t *testing.T) {
	for name, storage := range legacyStorages(t) {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, storage.Set("old-session", encodeV3Payload(t, map[any]any{"user_id": 42}), time.Hour))
			faulty := &failingDelete{Storage: storage, key: "old-session"}
			manager := session.NewManager(session.Config{CookieName: "sid", CustomStorage: faulty})
			store := manager.Store()

			_, err := store.Storage.Get("session:old-session")
			require.NoError(t, err)
			require.Error(t, store.Storage.Set("session:old-session", []byte("saved"), time.Hour))

			faulty.key = ""
			require.NoError(t, store.Storage.Set("session:old-session", []byte("saved"), time.Hour))
			old, err := storage.Get("old-session")
			require.NoError(t, err)
			assert.Nil(t, old, "the next save should retire the bare entry")
		})
	}
}
