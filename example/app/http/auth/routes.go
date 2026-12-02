package auth

import (
	"strings"
	"time"

	genesysauth "github.com/genesysflow/go-genesys/auth"
	"github.com/genesysflow/go-genesys/cache"
	"github.com/genesysflow/go-genesys/http"
	"github.com/genesysflow/go-genesys/http/middleware"
)

// Routes registers the authentication routes. Guests reach the forms;
// logout needs a session.
func (c *Controller) Routes(router *http.Router) {
	guest := genesysauth.GuestMiddleware(c.Guard, c.home())
	limit := c.throttle()

	router.Get("/login", c.ShowLogin, guest).Name("login")
	router.Post("/login", c.Login, guest, limit)

	router.Get("/register", c.ShowRegister, guest).Name("register")
	router.Post("/register", c.Register, guest, limit)

	router.Post("/logout", c.Logout).Name("logout")

	router.Get("/forgot-password", c.ShowForgotPassword, guest).Name("password.request")
	router.Post("/forgot-password", c.SendResetLink, guest, limit)

	router.Get("/reset-password", c.ShowResetPassword, guest).Name("password.reset")
	router.Post("/reset-password", c.ResetPassword, guest, limit)
}

// throttle rate-limits the endpoints that check a credential. An
// unthrottled login is a password guessed at machine speed, so this is
// on by default; the forms themselves are not limited, since reloading
// a page is not an attack.
//
// Set Controller.Limiter to the application's shared cache store so the
// limit holds across restarts and across instances - a per-process
// counter is only as good as one process.
func (c *Controller) throttle() http.MiddlewareFunc {
	store := c.Limiter
	if store == nil {
		store = cache.NewMemoryStore()
	}

	return middleware.Throttle(middleware.ThrottleConfig{
		Store:       store,
		Name:        "auth",
		MaxRequests: 10,
		Window:      time.Minute,

		// Keyed by address as well as IP, so one attacker cannot lock
		// every account out from a single address, and a shared office
		// NAT does not lock out the whole office.
		KeyFor: func(ctx *http.Context) string {
			return ctx.IP() + "|" + strings.ToLower(strings.TrimSpace(ctx.Input("email")))
		},
	})
}
