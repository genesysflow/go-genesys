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

// A map read from the session and changed in place is saved with the
// change, without the handler having to Set it again. Save writes an
// unchanged session's stored form back rather than re-encoding it; this
// holds because Fiber marks a session dirty when it hands out a value
// that can be changed in place, and it guards against that ever being
// lost.
func TestInPlaceChangesToSessionValuesAreSaved(t *testing.T) {
	h := newFlashHarness(t, func(app *fiber.App, _ *session.Manager) {
		app.Get("/start", func(c fiber.Ctx) error {
			require.NoError(t, session.GetFromContext(c).Set("cart", map[string]any{"apples": 1}))
			return c.SendString("ok")
		})
		app.Get("/add", func(c fiber.Ctx) error {
			cart := session.GetFromContext(c).Get("cart").(map[string]any)
			cart["pears"] = 2
			return c.SendString("ok")
		})
		app.Get("/read", func(c fiber.Ctx) error {
			cart, _ := session.GetFromContext(c).Get("cart").(map[string]any)
			_, hasPears := cart["pears"]
			if hasPears {
				return c.SendString("pears")
			}
			return c.SendString("no pears")
		})
	})

	h.get("/start")
	h.get("/add")
	assert.Equal(t, "pears", h.get("/read"))
}
