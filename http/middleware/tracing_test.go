package middleware_test

import (
	"errors"
	"fmt"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	genhttp "github.com/genesysflow/go-genesys/http"
	"github.com/genesysflow/go-genesys/http/middleware"
	"github.com/genesysflow/go-genesys/testutil"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// A panic that unwinds past Trace - Recover registered outside it - still
// ends the request's span, as a failure.
func TestTraceEndsTheSpanOfAPanickingRequest(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))

	k := newKernel(t)
	k.Use(middleware.Recover(&testutil.MockLogger{}), middleware.Trace(provider))
	k.GET("/boom", func(*genhttp.Context) error { panic("boom") })

	resp, err := k.Fiber().Test(httptest.NewRequest("GET", "/boom", nil), fiber.TestConfig{Timeout: 0})
	require.NoError(t, err)
	assert.Equal(t, 500, resp.StatusCode)

	spans := recorder.Ended()
	require.Len(t, spans, 1)
	assert.Equal(t, "GET /boom", spans[0].Name())
	assert.Equal(t, codes.Error, spans[0].Status().Code)
}

// An error a route returns that names a URL - an upstream call's - is
// recorded without the URL's query string.
func TestTraceRedactsAURLInTheRequestsError(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))

	k := newKernel(t)
	k.Use(middleware.Trace(provider))
	k.GET("/rates", func(*genhttp.Context) error {
		return fmt.Errorf("client: request stopped after 1 attempt(s): %w",
			&url.Error{Op: "Get", URL: "https://api.example.test/rates?api_key=secret", Err: errors.New("connection refused")})
	})

	resp, err := k.Fiber().Test(httptest.NewRequest("GET", "/rates", nil), fiber.TestConfig{Timeout: 0})
	require.NoError(t, err)
	assert.Equal(t, 500, resp.StatusCode)

	spans := recorder.Ended()
	require.Len(t, spans, 1)
	var recorded []string
	for _, event := range spans[0].Events() {
		for _, attr := range event.Attributes {
			recorded = append(recorded, attr.Value.String())
		}
	}
	require.NotEmpty(t, recorded)
	for _, value := range recorded {
		assert.NotContains(t, value, "secret")
	}
	assert.Contains(t, strings.Join(recorded, " "), "api.example.test/rates")
}
