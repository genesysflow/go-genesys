package tests

import (
	"testing"

	"github.com/genesysflow/go-genesys/database"
	"github.com/genesysflow/go-genesys/example/app/models"
	"github.com/genesysflow/go-genesys/example/database/factories"
	"github.com/genesysflow/go-genesys/testutil/dbtest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Registration writes the user, starts a session and lands them on the
// blog - the whole scaffolded flow, through the real routes.
func TestRegisterCreatesAUserAndSignsThemIn(t *testing.T) {
	h := boot(t)

	h.submit(t, "/register", "/register", map[string]string{
		"name":                  "Ada Lovelace",
		"email":                 "ada@example.com",
		"password":              "correct horse battery",
		"password_confirmation": "correct horse battery",
	}).AssertRedirect("/posts")

	dbtest.AssertDatabaseHas(t, "users", map[string]any{"email": "ada@example.com"})

	// The session survives: a guarded page is now reachable.
	h.visit(t, "/drafts/new").AssertOK()
}

// The password is hashed, never stored as typed.
func TestRegisterHashesThePassword(t *testing.T) {
	h := boot(t)

	h.submit(t, "/register", "/register", map[string]string{
		"name":                  "Ada Lovelace",
		"email":                 "ada@example.com",
		"password":              "correct horse battery",
		"password_confirmation": "correct horse battery",
	}).AssertRedirect()

	user, err := database.Query[models.User]().Where("email", "ada@example.com").First()
	require.NoError(t, err)
	assert.NotEqual(t, "correct horse battery", user.Password)
	assert.NotEmpty(t, user.Password)
}

// A mismatched confirmation goes back to the form with the message, and
// writes nothing.
func TestRegisterRejectsAMismatchedConfirmation(t *testing.T) {
	h := boot(t)

	h.submit(t, "/register", "/register", map[string]string{
		"name":                  "Ada Lovelace",
		"email":                 "ada@example.com",
		"password":              "correct horse battery",
		"password_confirmation": "something else",
	}).AssertRedirect(testOrigin + "/register")

	dbtest.AssertDatabaseMissing(t, "users", map[string]any{"email": "ada@example.com"})

	// Following the redirect, the form carries the error and the address
	// the user typed - but never the password.
	body := h.visit(t, "/register").AssertOK().BodyString()
	assert.Contains(t, body, "ada@example.com")
	assert.NotContains(t, body, "correct horse battery")
}

// Signing in with the right password starts a session.
func TestLoginWithValidCredentials(t *testing.T) {
	h := boot(t)
	user := h.author(t)

	h.submit(t, "/login", "/login", map[string]string{
		"email":    user.Email,
		"password": factories.Password,
	}).AssertRedirect("/posts")

	h.visit(t, "/drafts/new").AssertOK()
}

// A wrong password is refused, and the message never says which half was
// wrong.
func TestLoginWithTheWrongPassword(t *testing.T) {
	h := boot(t)
	user := h.author(t)

	h.submit(t, "/login", "/login", map[string]string{
		"email":    user.Email,
		"password": "not-the-password",
	}).AssertRedirect(testOrigin + "/login")

	body := h.visit(t, "/login").AssertOK().BodyString()
	assert.Contains(t, body, "These credentials do not match our records.")

	// Still a guest: the guarded page redirects to the login form.
	h.visit(t, "/drafts/new").AssertRedirect("/login")
}

// Logging out ends the session.
func TestLogoutEndsTheSession(t *testing.T) {
	h := boot(t)
	h.signIn(t, h.author(t))

	h.visit(t, "/drafts/new").AssertOK()

	h.form(t, "/logout", nil).AssertRedirect("/")

	h.visit(t, "/drafts/new").AssertRedirect("/login")
}

// A signed-in user has no business on the login form.
func TestLoginFormRedirectsAnAuthenticatedUser(t *testing.T) {
	h := boot(t)
	h.signIn(t, h.author(t))

	h.visit(t, "/login").AssertRedirect("/posts")
}

// Writing needs a session.
func TestGuestsAreSentToTheLoginForm(t *testing.T) {
	h := boot(t)

	h.visit(t, "/drafts/new").AssertRedirect("/login")
}

// A form submitted without the CSRF token is refused, whatever it says.
func TestFormsWithoutACSRFTokenAreRefused(t *testing.T) {
	h := boot(t)
	h.signIn(t, h.author(t))

	h.tc.WithoutCSRF().PostForm("/posts", map[string]string{
		"title": "No token here",
		"body":  "A body long enough to pass the rules for sure.",
	}).AssertForbidden()

	dbtest.AssertDatabaseMissing(t, "posts", map[string]any{"title": "No token here"})
}

// A guest who tried to reach a page lands on it after signing in.
func TestLoginReturnsToWhereTheGuestWasHeaded(t *testing.T) {
	h := boot(t)
	user := h.author(t)

	h.visit(t, "/drafts/new").AssertRedirect("/login")
	h.signIn(t, user)

	// The redirect after login went to the guarded page, not the home
	// page.
	h.tc.Get("/drafts/new").AssertOK()
}

// The destination is not a place an attacker can choose. A session
// carrying an off-site URL is ignored in favour of the fallback.
func TestLoginWillNotFollowAnOffsiteDestination(t *testing.T) {
	h := boot(t)
	user := h.author(t)

	// Reach the login form so a session exists, then plant the URL.
	h.visit(t, "/login").AssertOK()
	h.plantIntended(t, "https://evil.example.com/phish")

	h.form(t, "/login", map[string]string{
		"email":    user.Email,
		"password": factories.Password,
	}).AssertRedirect("/posts")
}

// Registration keeps the name the reader typed, not their address.
func TestRegisterKeepsTheName(t *testing.T) {
	h := boot(t)

	h.submit(t, "/register", "/register", map[string]string{
		"name":                  "Ada Lovelace",
		"email":                 "ada@example.com",
		"password":              "correct horse battery",
		"password_confirmation": "correct horse battery",
	}).AssertRedirect("/posts")

	dbtest.AssertDatabaseHas(t, "users", map[string]any{"email": "ada@example.com", "name": "Ada Lovelace"})
}

// An address already registered is refused with a message on the form,
// not by the unique index as a server error.
func TestRegisterRefusesARegisteredAddress(t *testing.T) {
	h := boot(t)
	user := h.author(t)

	h.submit(t, "/register", "/register", map[string]string{
		"name":                  "Ada Again",
		"email":                 user.Email,
		"password":              "correct horse battery",
		"password_confirmation": "correct horse battery",
	}).AssertRedirect(testOrigin + "/register")

	assert.Contains(t, h.visit(t, "/register").AssertOK().BodyString(), "That email address is already registered.")
}

// "Remember me" sets the cookie that signs the reader back in once the
// session has ended; a plain login does not.
func TestLoginRemembersTheUserWhenAsked(t *testing.T) {
	h := boot(t)
	user := h.author(t)

	plain := h.submit(t, "/login", "/login", map[string]string{
		"email":    user.Email,
		"password": factories.Password,
	}).AssertRedirect("/posts")
	assert.Nil(t, plain.Cookie("remember_web"))

	h = boot(t)
	user = h.author(t)
	remembered := h.submit(t, "/login", "/login", map[string]string{
		"email":    user.Email,
		"password": factories.Password,
		"remember": "1",
	}).AssertRedirect("/posts")
	require.NotNil(t, remembered.Cookie("remember_web"), "a remembered login must set the remember-me cookie")
	assert.True(t, remembered.Cookie("remember_web").HttpOnly)
}
