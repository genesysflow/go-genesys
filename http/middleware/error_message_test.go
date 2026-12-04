package middleware_test

import (
	"encoding/json"
	"io"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/genesysflow/go-genesys/foundation"
	genhttp "github.com/genesysflow/go-genesys/http"
	"github.com/genesysflow/go-genesys/http/middleware"
	"github.com/genesysflow/go-genesys/log"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// errorBody requests path and decodes the JSON error it answers with.
func errorBody(t *testing.T, k *genhttp.Kernel, method, path string, status int) map[string]any {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	req.Header.Set("Accept", "application/json")
	resp, err := k.Fiber().Test(req, fiber.TestConfig{Timeout: 0})
	require.NoError(t, err)
	require.Equal(t, status, resp.StatusCode)
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	var body map[string]any
	require.NoError(t, json.Unmarshal(raw, &body), string(raw))
	return body
}

// Every JSON error the middleware answers with itself carries message -
// what the error handler's bodies and the 422 carry - beside the error
// key it always had, so a client reads message whatever went wrong.
func TestMiddlewareErrorBodiesCarryAMessage(t *testing.T) {
	k := newKernel(t)
	csrf := middleware.CSRF(middleware.CSRFConfig{Secret: []byte("0123456789abcdef0123456789abcdef")})
	k.POST("/form", func(ctx *genhttp.Context) error { return nil }, csrf)
	k.GET("/limited", func(ctx *genhttp.Context) error { return nil }, middleware.RateLimiter(0, time.Minute))
	k.GET("/slow", func(ctx *genhttp.Context) error {
		<-ctx.Request().Context().Done()
		return ctx.Request().Context().Err()
	}, middleware.Timeout(10*time.Millisecond))

	for _, c := range []struct {
		method, path string
		status       int
		message      string
	}{
		{"POST", "/form", 403, "CSRF token mismatch"},
		{"GET", "/limited", 429, "Too Many Requests"},
		{"GET", "/slow", 408, "Request Timeout"},
	} {
		body := errorBody(t, k, c.method, c.path, c.status)
		assert.Equal(t, c.message, body["message"], c.path)
		assert.Equal(t, c.message, body["error"], c.path)
	}
}

// Recover answers a panic itself when no error handler is bound.
func TestRecoverWithoutAnErrorHandlerCarriesAMessage(t *testing.T) {
	app := foundation.New(t.TempDir())
	require.NoError(t, app.Boot())
	k := genhttp.NewKernel(app, genhttp.KernelConfig{DisableStartupMessage: true})
	k.Use(middleware.Recover(log.New(io.Discard)))
	k.GET("/boom", func(ctx *genhttp.Context) error { panic("boom") })

	body := errorBody(t, k, "GET", "/boom", 500)
	assert.Equal(t, "Internal Server Error", body["message"])
	assert.Equal(t, "Internal Server Error", body["error"])
}

// So do the controller's and the context's own error helpers.
func TestErrorHelpersCarryAMessage(t *testing.T) {
	k := newKernel(t)
	controller := &genhttp.Controller{}
	k.GET("/controller", func(ctx *genhttp.Context) error {
		return controller.Error(ctx, 409, "Already taken")
	})
	k.GET("/bad", func(ctx *genhttp.Context) error { return ctx.BadRequest("Bad input") })
	k.GET("/missing", func(ctx *genhttp.Context) error { return ctx.NotFound() })

	controllerBody := errorBody(t, k, "GET", "/controller", 409)
	assert.Equal(t, "Already taken", controllerBody["message"])
	assert.Equal(t, "Already taken", controllerBody["error"])
	assert.Equal(t, false, controllerBody["success"])

	assert.Equal(t, "Bad input", errorBody(t, k, "GET", "/bad", 400)["message"])
	assert.Equal(t, "Not Found", errorBody(t, k, "GET", "/missing", 404)["message"])
}
