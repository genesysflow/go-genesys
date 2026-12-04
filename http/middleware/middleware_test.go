package middleware_test

import (
	"context"
	"encoding/base64"
	"io"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/genesysflow/go-genesys/database"
	"github.com/genesysflow/go-genesys/foundation"
	genhttp "github.com/genesysflow/go-genesys/http"
	"github.com/genesysflow/go-genesys/http/middleware"
	"github.com/genesysflow/go-genesys/providers"
	"github.com/genesysflow/go-genesys/testutil"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newKernel builds a booted kernel for middleware tests.
func newKernel(t *testing.T) *genhttp.Kernel {
	t.Helper()

	app := foundation.New()
	require.NoError(t, app.Register(&providers.AppServiceProvider{}))
	require.NoError(t, app.Boot())

	return genhttp.NewKernel(app, genhttp.KernelConfig{DisableStartupMessage: true})
}

// TestRateLimiterConcurrentAccess drives the limiter from many goroutines at
// once.
//
// The map backing the limiter is shared by every in-flight request. An
// unsynchronised version fails here as "concurrent map read and map write" — a
// runtime fatal error that kills the process and cannot be recovered — so this
// test guards against a remotely triggerable crash, not just a lost counter.
func TestRateLimiterConcurrentAccess(t *testing.T) {
	k := newKernel(t)
	// A limit high enough that nothing is rejected: this test is about safe
	// concurrent access, not about the limit itself.
	k.Use(middleware.RateLimiter(1_000_000, time.Minute))
	k.GET("/", func(ctx *genhttp.Context) error { return ctx.String("ok") })

	var wg sync.WaitGroup
	for range 300 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := k.Fiber().Test(httptest.NewRequest("GET", "/", nil), fiber.TestConfig{Timeout: 0})
			assert.NoError(t, err)
			if resp != nil {
				assert.Equal(t, 200, resp.StatusCode)
			}
		}()
	}
	wg.Wait()
}

// TestRateLimiterEnforcesLimit checks the limiter actually rejects.
func TestRateLimiterEnforcesLimit(t *testing.T) {
	k := newKernel(t)
	k.Use(middleware.RateLimiter(3, time.Minute))
	k.GET("/", func(ctx *genhttp.Context) error { return ctx.String("ok") })

	var statuses []int
	for range 5 {
		resp, err := k.Fiber().Test(httptest.NewRequest("GET", "/", nil), fiber.TestConfig{Timeout: 0})
		require.NoError(t, err)
		statuses = append(statuses, resp.StatusCode)
	}

	assert.Equal(t, []int{200, 200, 200, 429, 429}, statuses)
}

// TestRateLimiterRetryAfterIsSeconds verifies the Retry-After header is a
// delta-seconds value. A Go duration string such as "1m0s" is not valid there
// and clients ignore it.
func TestRateLimiterRetryAfterIsSeconds(t *testing.T) {
	k := newKernel(t)
	k.Use(middleware.RateLimiter(1, 90*time.Second))
	k.GET("/", func(ctx *genhttp.Context) error { return ctx.String("ok") })

	_, err := k.Fiber().Test(httptest.NewRequest("GET", "/", nil), fiber.TestConfig{Timeout: 0})
	require.NoError(t, err)

	resp, err := k.Fiber().Test(httptest.NewRequest("GET", "/", nil), fiber.TestConfig{Timeout: 0})
	require.NoError(t, err)
	require.Equal(t, 429, resp.StatusCode)

	retryAfter := resp.Header.Get("Retry-After")
	seconds, err := strconv.Atoi(retryAfter)
	require.NoErrorf(t, err, "Retry-After %q must be an integer number of seconds", retryAfter)
	assert.Equal(t, 90, seconds)
}

// TestBasicAuthRejectsInvalidCredentials is the regression test for an auth
// bypass: an earlier implementation accepted any non-empty Authorization
// header without ever checking the credentials.
func TestBasicAuthRejectsInvalidCredentials(t *testing.T) {
	k := newKernel(t)
	k.Use(middleware.BasicAuth(map[string]string{"alice": "correct-horse"}))
	k.GET("/secret", func(ctx *genhttp.Context) error { return ctx.String("classified") })

	basic := func(raw string) string {
		return "Basic " + base64.StdEncoding.EncodeToString([]byte(raw))
	}

	cases := []struct {
		name   string
		header string
		want   int
	}{
		{"no header", "", 401},
		{"garbage header", "x", 401},
		{"bearer instead of basic", "Bearer sometoken", 401},
		{"malformed base64", "Basic !!!!not-base64!!!!", 401},
		{"no colon separator", basic("alicecorrect-horse"), 401},
		{"unknown user", basic("mallory:correct-horse"), 401},
		{"known user wrong password", basic("alice:wrong"), 401},
		{"empty password", basic("alice:"), 401},
		{"correct credentials", basic("alice:correct-horse"), 200},
		{"lowercase scheme still valid", "basic " + base64.StdEncoding.EncodeToString([]byte("alice:correct-horse")), 200},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/secret", nil)
			if tc.header != "" {
				req.Header.Set("Authorization", tc.header)
			}

			resp, err := k.Fiber().Test(req, fiber.TestConfig{Timeout: 0})
			require.NoError(t, err)
			assert.Equal(t, tc.want, resp.StatusCode)

			if tc.want == 401 {
				assert.Contains(t, resp.Header.Get("WWW-Authenticate"), "Basic",
					"a rejection must carry a challenge")

				body, _ := io.ReadAll(resp.Body)
				assert.NotContains(t, string(body), "classified",
					"handler body must never leak on a rejected request")
			}
		})
	}
}

// TestTimeoutDoesNotOutliveTheRequest verifies the handler has finished by the
// time the middleware returns.
//
// An implementation that runs the handler in a goroutine and abandons it at
// the deadline leaves that goroutine writing into a *fiber.Ctx which Fiber has
// already recycled onto another connection, corrupting an unrelated client's
// response. Under -race that shows up as a race between Ctx.SendString and
// ReleaseCtx.
func TestTimeoutDoesNotOutliveTheRequest(t *testing.T) {
	k := newKernel(t)
	k.Use(middleware.Timeout(50 * time.Millisecond))

	var (
		mu       sync.Mutex
		finished bool
	)

	k.GET("/slow", func(ctx *genhttp.Context) error {
		// A cooperative handler: it observes the deadline it was given.
		select {
		case <-ctx.Request().Context().Done():
		case <-time.After(5 * time.Second):
		}
		mu.Lock()
		finished = true
		mu.Unlock()
		return ctx.Request().Context().Err()
	})

	resp, err := k.Fiber().Test(httptest.NewRequest("GET", "/slow", nil), fiber.TestConfig{Timeout: 0})
	require.NoError(t, err)
	assert.Equal(t, 408, resp.StatusCode)

	// The handler must be done before the response was produced; no goroutine
	// may still be holding the context.
	mu.Lock()
	defer mu.Unlock()
	assert.True(t, finished, "handler must complete before the middleware returns")
}

// TestTimeoutPassesThroughFastHandlers checks the happy path is untouched.
func TestTimeoutPassesThroughFastHandlers(t *testing.T) {
	k := newKernel(t)
	k.Use(middleware.Timeout(2 * time.Second))
	k.GET("/", func(ctx *genhttp.Context) error { return ctx.String("quick") })

	resp, err := k.Fiber().Test(httptest.NewRequest("GET", "/", nil), fiber.TestConfig{Timeout: 0})
	require.NoError(t, err)
	assert.Equal(t, 200, resp.StatusCode)

	body, _ := io.ReadAll(resp.Body)
	assert.Equal(t, "quick", string(body))
}

// TestSecureHSTSHeaderIsWellFormed guards the header value formatting.
//
// "max-age=" + string(rune(n)) yields the Unicode character with code point n,
// producing a header browsers silently discard — HSTS would look configured
// while never applying.
func TestSecureHSTSHeaderIsWellFormed(t *testing.T) {
	k := newKernel(t)
	k.Use(middleware.Secure(middleware.SecureConfig{
		HSTSMaxAge:            31536000,
		HSTSIncludeSubdomains: true,
		ContentTypeNosniff:    "nosniff",
	}))
	k.GET("/", func(ctx *genhttp.Context) error { return ctx.String("ok") })

	resp, err := k.Fiber().Test(httptest.NewRequest("GET", "/", nil), fiber.TestConfig{Timeout: 0})
	require.NoError(t, err)

	hsts := resp.Header.Get("Strict-Transport-Security")
	assert.Equal(t, "max-age=31536000; includeSubDomains", hsts)
	assert.True(t, strings.HasPrefix(hsts, "max-age=31536000"))
	assert.Equal(t, "nosniff", resp.Header.Get("X-Content-Type-Options"))
}

// TestSecureOmitsHSTSByDefault: enabling HSTS on a host not yet fully served
// over TLS locks clients out for the max-age lifetime, so it must be opt-in.
func TestSecureOmitsHSTSByDefault(t *testing.T) {
	k := newKernel(t)
	k.Use(middleware.Secure())
	k.GET("/", func(ctx *genhttp.Context) error { return ctx.String("ok") })

	resp, err := k.Fiber().Test(httptest.NewRequest("GET", "/", nil), fiber.TestConfig{Timeout: 0})
	require.NoError(t, err)
	assert.Empty(t, resp.Header.Get("Strict-Transport-Security"))
}

// TestCORSSetsVaryOnOrigin: without Vary, a shared cache can serve one
// origin's Access-Control-Allow-Origin to a different origin.
func TestCORSSetsVaryOnOrigin(t *testing.T) {
	k := newKernel(t)
	k.Use(middleware.CORS(middleware.CORSConfig{
		AllowOrigins: "https://app.example.com,https://admin.example.com",
		AllowMethods: "GET",
		MaxAge:       3600,
	}))
	k.GET("/", func(ctx *genhttp.Context) error { return ctx.String("ok") })

	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("Origin", "https://app.example.com")
	resp, err := k.Fiber().Test(req, fiber.TestConfig{Timeout: 0})
	require.NoError(t, err)

	assert.Equal(t, "https://app.example.com", resp.Header.Get("Access-Control-Allow-Origin"))
	assert.Contains(t, resp.Header.Get("Vary"), "Origin")
	// Max-Age must be a number, not a Unicode code point.
	assert.Equal(t, "3600", resp.Header.Get("Access-Control-Max-Age"))
}

// TestCORSRejectsUnlistedOrigin verifies a non-allowlisted origin gets no CORS
// grant.
func TestCORSRejectsUnlistedOrigin(t *testing.T) {
	k := newKernel(t)
	k.Use(middleware.CORS(middleware.CORSConfig{AllowOrigins: "https://app.example.com"}))
	k.GET("/", func(ctx *genhttp.Context) error { return ctx.String("ok") })

	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("Origin", "https://evil.example")
	resp, err := k.Fiber().Test(req, fiber.TestConfig{Timeout: 0})
	require.NoError(t, err)

	assert.Empty(t, resp.Header.Get("Access-Control-Allow-Origin"))
}

// TestCORSRefusesWildcardWithCredentials: reflecting every origin with
// Allow-Credentials would be a full same-origin-policy bypass, so the
// combination is rejected loudly at construction time.
func TestCORSRefusesWildcardWithCredentials(t *testing.T) {
	assert.PanicsWithValue(t,
		`middleware: CORS AllowOrigins "*" cannot be combined with AllowCredentials; list the origins explicitly`,
		func() {
			middleware.CORS(middleware.CORSConfig{
				AllowOrigins:     "*",
				AllowCredentials: true,
			})
		})
}

// TestCORSCredentialsWithExplicitOrigins: an allowlist plus credentials
// is the supported way to serve credentialed cross-origin requests.
func TestCORSCredentialsWithExplicitOrigins(t *testing.T) {
	k := newKernel(t)
	k.Use(middleware.CORS(middleware.CORSConfig{
		AllowOrigins:     "https://app.example.com",
		AllowCredentials: true,
	}))
	k.GET("/", func(ctx *genhttp.Context) error { return ctx.String("ok") })

	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("Origin", "https://app.example.com")
	resp, err := k.Fiber().Test(req, fiber.TestConfig{Timeout: 0})
	require.NoError(t, err)

	assert.Equal(t, "true", resp.Header.Get("Access-Control-Allow-Credentials"))
	assert.Equal(t, "https://app.example.com", resp.Header.Get("Access-Control-Allow-Origin"))
	assert.Contains(t, resp.Header.Get("Vary"), "Origin")
}

// The request log carries the status the client actually received, even
// when the handler returned an error that is only rendered after the
// middleware chain has finished.
func TestLoggerRecordsTheStatusOfAReturnedError(t *testing.T) {
	logger := &statusRecorder{}
	k := newKernel(t)
	k.Use(middleware.Logger(logger))
	k.GET("/missing", func(ctx *genhttp.Context) error {
		return fiber.NewError(fiber.StatusNotFound, "no such thing")
	})
	k.GET("/ok", func(ctx *genhttp.Context) error { return ctx.String("ok") })

	tc := genhttp.NewTestCase(t, k)
	tc.Get("/missing").AssertStatus(404)
	tc.Get("/ok").AssertOK()

	assert.Equal(t, []any{404, 200}, logger.statuses)
}

// statusRecorder is a logger that keeps the status field of each record.
type statusRecorder struct {
	testutil.MockLogger
	statuses []any
}

func (l *statusRecorder) Info(msg string, fields ...any) {
	for i := 0; i+1 < len(fields); i += 2 {
		if fields[i] == "status" {
			l.statuses = append(l.statuses, fields[i+1])
		}
	}
}

// The deadline Timeout sets reaches an ORM query given the request's
// context, which then fails rather than running past it.
func TestTimeoutStopsAnORMQuery(t *testing.T) {
	manager := database.NewManager(database.Config{
		Default:     "test",
		Connections: map[string]database.ConnectionConfig{"test": {Driver: "sqlite", Database: ":memory:"}},
	})
	t.Cleanup(func() {
		database.SetDefault(nil)
		manager.Close()
	})
	database.SetDefault(manager)
	_, err := manager.Statement(`CREATE TABLE widgets (id INTEGER PRIMARY KEY AUTOINCREMENT, created_at TIMESTAMP, updated_at TIMESTAMP)`)
	require.NoError(t, err)

	k := newKernel(t)
	k.Use(middleware.Timeout(time.Millisecond))
	var queryErr error
	k.GET("/widgets", func(ctx *genhttp.Context) error {
		<-ctx.Context().Done() // the handler is slow; the deadline passes
		_, queryErr = database.All[widget](database.Context(ctx.Context()))
		return queryErr
	})

	resp, err := k.Fiber().Test(httptest.NewRequest("GET", "/widgets", nil), fiber.TestConfig{Timeout: 0})
	require.NoError(t, err)
	assert.Equal(t, 408, resp.StatusCode)
	assert.ErrorIs(t, queryErr, context.DeadlineExceeded)
}

type widget struct{ database.Model }
