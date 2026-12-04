package client_test

import (
	"context"
	"encoding/json"
	"io"
	nethttp "net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/genesysflow/go-genesys/client"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestGetWithHeadersAndQuery(t *testing.T) {
	server := httptest.NewServer(nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		assert.Equal(t, "Bearer tok-1", r.Header.Get("Authorization"))
		assert.Equal(t, "42", r.URL.Query().Get("page"))
		w.Header().Set("X-Custom", "yes")
		json.NewEncoder(w).Encode(map[string]any{"ok": true})
	}))
	defer server.Close()

	resp, err := client.New().
		WithToken("tok-1").
		WithQuery("page", "42").
		Get(server.URL)
	require.NoError(t, err)

	assert.Equal(t, 200, resp.Status())
	assert.True(t, resp.Successful())
	assert.False(t, resp.Failed())
	assert.Equal(t, "yes", resp.Header("X-Custom"))

	var body map[string]any
	require.NoError(t, resp.JSON(&body))
	assert.Equal(t, true, body["ok"])
}

func TestPostJSONBody(t *testing.T) {
	server := httptest.NewServer(nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
		raw, _ := io.ReadAll(r.Body)
		assert.JSONEq(t, `{"name":"Alice"}`, string(raw))
		w.WriteHeader(201)
	}))
	defer server.Close()

	resp, err := client.New().Post(server.URL, map[string]string{"name": "Alice"})
	require.NoError(t, err)
	assert.Equal(t, 201, resp.Status())
}

func TestPostFormBody(t *testing.T) {
	server := httptest.NewServer(nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		assert.Equal(t, "application/x-www-form-urlencoded", r.Header.Get("Content-Type"))
		require.NoError(t, r.ParseForm())
		assert.Equal(t, "Alice", r.PostForm.Get("name"))
	}))
	defer server.Close()

	resp, err := client.New().AsForm().Post(server.URL, map[string]string{"name": "Alice"})
	require.NoError(t, err)
	assert.True(t, resp.Successful())
}

func TestBaseURLAndBasicAuth(t *testing.T) {
	server := httptest.NewServer(nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		user, pass, ok := r.BasicAuth()
		assert.True(t, ok)
		assert.Equal(t, "user", user)
		assert.Equal(t, "pass", pass)
		assert.Equal(t, "/v1/things", r.URL.Path)
	}))
	defer server.Close()

	resp, err := client.New().
		BaseURL(server.URL).
		WithBasicAuth("user", "pass").
		Get("/v1/things")
	require.NoError(t, err)
	assert.True(t, resp.Successful())
}

func TestRetryOnServerError(t *testing.T) {
	var calls atomic.Int64
	server := httptest.NewServer(nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		if calls.Add(1) < 3 {
			w.WriteHeader(500)
			return
		}
		w.WriteHeader(200)
	}))
	defer server.Close()

	resp, err := client.New().Retry(3, time.Millisecond).Get(server.URL)
	require.NoError(t, err)
	assert.Equal(t, 200, resp.Status())
	assert.EqualValues(t, 3, calls.Load())
}

func TestClientErrorNotRetried(t *testing.T) {
	var calls atomic.Int64
	server := httptest.NewServer(nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		calls.Add(1)
		w.WriteHeader(404)
	}))
	defer server.Close()

	resp, err := client.New().Retry(3, time.Millisecond).Get(server.URL)
	require.NoError(t, err)
	assert.Equal(t, 404, resp.Status())
	assert.True(t, resp.ClientError())
	assert.EqualValues(t, 1, calls.Load(), "4xx responses must not be retried")
}

// A cancelled context stops the request, and stops a retry loop from
// sleeping through its delays.
func TestWithContextStopsRequestsAndRetries(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		hits.Add(1)
		w.WriteHeader(503)
	}))
	defer server.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := client.New().WithContext(ctx).Get(server.URL)
	require.ErrorIs(t, err, context.Canceled)
	assert.Zero(t, hits.Load())

	ctx, cancel = context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	started := time.Now()
	_, err = client.New().WithContext(ctx).Retry(5, time.Hour).Get(server.URL)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(started), 5*time.Second)
	assert.Equal(t, int32(1), hits.Load())
}

// A failed traced request records its error without the URL's query
// string; the caller still gets the whole error.
func TestTracedRequestErrorsLeaveTheQueryOut(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	ctx, parent := provider.Tracer("test").Start(context.Background(), "request")
	defer parent.End()

	server := httptest.NewServer(nethttp.HandlerFunc(func(nethttp.ResponseWriter, *nethttp.Request) {}))
	target := server.URL + "/rates?api_key=secret"
	server.Close() // nothing listens: the request fails in Do

	_, err := client.New().WithContext(ctx).Get(target)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "secret", "the caller's error is untouched")

	spans := recorder.Ended()
	require.Len(t, spans, 1)
	assert.NotContains(t, spans[0].Status().Description, "secret")
	assert.Contains(t, spans[0].Status().Description, "/rates")
	for _, event := range spans[0].Events() {
		for _, attr := range event.Attributes {
			assert.NotContains(t, attr.Value.String(), "secret")
		}
	}
}
