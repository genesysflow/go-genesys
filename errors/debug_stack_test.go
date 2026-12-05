package errors_test

import (
	"encoding/json"
	"io"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func debugJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	t.Setenv("APP_DEBUG", "true")
	k := errorKernel(t)

	req := httptest.NewRequest("GET", path, nil)
	req.Header.Set("Accept", "application/json")
	resp, err := k.Fiber().Test(req, fiber.TestConfig{Timeout: 0})
	require.NoError(t, err)

	var body map[string]any
	raw, _ := io.ReadAll(resp.Body)
	require.NoError(t, json.Unmarshal(raw, &body), string(raw))
	return body
}

// In debug mode a client error says what went wrong, but carries no stack:
// the stack of the code that refused a request says nothing about it.
func TestDebugClientErrorsCarryNoStack(t *testing.T) {
	body := debugJSON(t, "/missing")

	assert.Equal(t, float64(404), body["status"])
	assert.Equal(t, "Page not found", body["error"])
	assert.Equal(t, "Page not found", body["message"], "message mirrors error, as in the validation shape")
	assert.Equal(t, false, body["success"])
	assert.Contains(t, body, "exception")
	assert.NotContains(t, body, "stack")
}

// A server error in debug mode still carries its stack.
func TestDebugServerErrorsCarryTheirStack(t *testing.T) {
	body := debugJSON(t, "/boom")

	assert.Equal(t, float64(500), body["status"])
	assert.Contains(t, body["stack"], "goroutine")
	assert.Equal(t, body["error"], body["message"])
}

// The HTML page follows the same rule.
func TestDebugHTMLClientErrorsCarryNoStack(t *testing.T) {
	t.Setenv("APP_DEBUG", "true")
	k := errorKernel(t)

	req := httptest.NewRequest("GET", "/missing", nil)
	req.Header.Set("Accept", "text/html")
	resp, err := k.Fiber().Test(req, fiber.TestConfig{Timeout: 0})
	require.NoError(t, err)

	body, _ := io.ReadAll(resp.Body)
	assert.Equal(t, 404, resp.StatusCode)
	assert.Contains(t, string(body), "Page not found")
	assert.NotContains(t, string(body), "goroutine")
}
