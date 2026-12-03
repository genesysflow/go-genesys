package http_test

import (
	"io"
	"net/http/httptest"
	"testing"

	"github.com/genesysflow/go-genesys/http/middleware"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// A traced browser form that fails validation is recorded with the
// redirect the browser gets, and its errors still reach the form.
func TestTracedValidationFailureRecordsTheRedirect(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	k := webKernel(t)
	k.Use(middleware.Trace(provider))

	status, _, cookie := postInvalidForm(t, k, map[string]string{"Accept": "text/html"})
	require.Equal(t, 302, status)

	var recorded int64
	for _, span := range recorder.Ended() {
		for _, attr := range span.Attributes() {
			if attr.Key == "http.response.status_code" {
				recorded = attr.Value.AsInt64()
			}
		}
	}
	assert.Equal(t, int64(302), recorded)

	follow := httptest.NewRequest("GET", "/users/create", nil)
	follow.Header.Set("Cookie", cookie)
	resp, err := k.Fiber().Test(follow, fiber.TestConfig{Timeout: 0})
	require.NoError(t, err)
	body, _ := io.ReadAll(resp.Body)
	assert.Contains(t, string(body), `"anyErrors":true`, "the errors were flashed")
}
