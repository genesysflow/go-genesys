package session_test

import (
	"testing"

	"github.com/genesysflow/go-genesys/session"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ID reports the session's current ID, not the one it was loaded with:
// after Regenerate - a login - the caller recording it wants the new one,
// which is also the one the client is sent.
func TestIDFollowsRegenerate(t *testing.T) {
	var before, after string
	h := newFlashHarness(t, func(app *fiber.App, _ *session.Manager) {
		app.Get("/login", func(c fiber.Ctx) error {
			sess := session.GetFromContext(c)
			require.NoError(t, sess.Set("user_id", 7))
			before = sess.ID()
			require.NoError(t, sess.Regenerate())
			after = sess.ID()
			return c.SendString("ok")
		})
	})

	h.get("/login")
	require.NotEmpty(t, before)
	assert.NotEqual(t, before, after, "the ID should change on Regenerate")
	assert.Contains(t, h.cookies, "harness_session="+after, "the client holds the regenerated ID")
}

// A session read and left untouched keeps its data request after request.
// Save writes the stored snapshot back rather than re-encoding it, so this
// guards that path: an unchanged session must round-trip intact.
func TestUnchangedSessionKeepsItsData(t *testing.T) {
	h := newFlashHarness(t, func(app *fiber.App, _ *session.Manager) {
		app.Get("/set", func(c fiber.Ctx) error {
			require.NoError(t, session.GetFromContext(c).Set("name", "Ada"))
			return c.SendString("ok")
		})
		app.Get("/read", func(c fiber.Ctx) error {
			return c.SendString(session.GetFromContext(c).GetString("name"))
		})
	})

	h.get("/set")
	for range 3 {
		assert.Equal(t, "Ada", h.get("/read"))
	}
}
