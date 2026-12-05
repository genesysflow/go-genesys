package middleware_test

import (
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/genesysflow/go-genesys/cache"
	"github.com/genesysflow/go-genesys/foundation"
	genhttp "github.com/genesysflow/go-genesys/http"
	"github.com/genesysflow/go-genesys/http/middleware"
	"github.com/genesysflow/go-genesys/providers"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// brokenStore cannot count anything.
type brokenStore struct{ cache.Store }

func (brokenStore) Add(string, any, time.Duration) (bool, error) {
	return false, errors.New("redis: connection refused")
}

func status(t *testing.T, kernel *genhttp.Kernel) int {
	t.Helper()
	resp, err := kernel.Fiber().Test(httptest.NewRequest("GET", "/limited", nil), fiber.TestConfig{Timeout: 0})
	require.NoError(t, err)
	return resp.StatusCode
}

// A store that fails lets the request through by default - documented,
// and now logged - and refuses it with FailClosed.
func TestThrottleFailsOpenUnlessToldToFailClosed(t *testing.T) {
	open := throttledKernel(t, middleware.ThrottleConfig{Store: brokenStore{}, MaxRequests: 1})
	assert.Equal(t, 200, status(t, open))
	assert.Equal(t, 200, status(t, open))

	closed := throttledKernel(t, middleware.ThrottleConfig{Store: brokenStore{}, MaxRequests: 1, FailClosed: true})
	assert.Equal(t, 500, status(t, closed))
}

// With no Store, the limiter counts in the application's default cache
// store, resolved from the application - no store to fetch from the
// container in a route file.
func TestThrottleUsesTheDefaultCacheStore(t *testing.T) {
	app := foundation.New(t.TempDir())
	require.NoError(t, app.Register(&providers.CacheServiceProvider{}))
	require.NoError(t, app.Boot())
	kernel := genhttp.NewKernel(app, genhttp.KernelConfig{DisableStartupMessage: true})
	kernel.GET("/limited", func(ctx *genhttp.Context) error { return ctx.String("ok") },
		middleware.Throttle(middleware.ThrottleConfig{Name: "links", MaxRequests: 1}))

	assert.Equal(t, 200, status(t, kernel))
	assert.Equal(t, 429, status(t, kernel))
}

// With no Store and no cache to take the default from, the limiter cannot
// count at all. A route file registering it stops the boot; built outside
// one, every request it guards is refused with the reason - the base
// panicked on the nil store instead.
func TestThrottleWithoutAStoreOrACacheRefusesWithTheReason(t *testing.T) {
	kernel := throttledKernel(t, middleware.ThrottleConfig{Name: "links", MaxRequests: 1})
	assert.Equal(t, 500, status(t, kernel))
}
