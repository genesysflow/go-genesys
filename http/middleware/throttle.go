package middleware

import (
	"fmt"
	"time"

	"github.com/genesysflow/go-genesys/cache"
	"github.com/genesysflow/go-genesys/container"
	"github.com/genesysflow/go-genesys/contracts"
	"github.com/genesysflow/go-genesys/http"
	"github.com/genesysflow/go-genesys/internal/registration"
)

// ThrottleConfig configures a named, cache-backed rate limiter -
// Laravel's throttle:60,1 with a shared store, so limits hold across
// restarts and across instances when the store is Redis.
type ThrottleConfig struct {
	// Store persists the counters. Left nil, it is the application's
	// default cache store (cache.default), resolved from the application
	// serving the request - and checked when the route files register,
	// so a misconfigured default stops the boot.
	Store cache.Store

	// Name namespaces the limiter ("api", "login", ...). Default "global".
	Name string

	// MaxRequests allowed per window. Default 60.
	MaxRequests int

	// Window duration. Default one minute.
	Window time.Duration

	// KeyFor derives the per-client key. Defaults to the client IP, so
	// each IP gets its own allowance.
	KeyFor func(ctx *http.Context) string

	// FailClosed answers a request with the store's error (a 500) when
	// the store cannot count it. By default the limiter fails open: the
	// request goes through unlimited, and the error is logged, so a
	// cache outage does not take the site down with it. Fail closed
	// where an unlimited request costs more than a refused one - a login
	// or a password reset, say.
	FailClosed bool
}

// Throttle rate-limits requests using a cache store. Responses carry
// X-RateLimit-Limit / X-RateLimit-Remaining, and rejected requests get
// a 429 with a Retry-After header:
//
//	r.Post("/links", links.Store, middleware.Throttle(middleware.ThrottleConfig{Name: "links", MaxRequests: 30}))
//
// With no Store it counts in the application's default cache store. A
// store that fails lets the request through (see FailClosed).
func Throttle(config ThrottleConfig) http.MiddlewareFunc {
	if config.Name == "" {
		config.Name = "global"
	}
	if config.MaxRequests <= 0 {
		config.MaxRequests = 60
	}
	if config.Window <= 0 {
		config.Window = time.Minute
	}
	if config.KeyFor == nil {
		config.KeyFor = func(ctx *http.Context) string { return ctx.IP() }
	}

	stores := &resolved[cache.Store]{}
	if config.Store == nil {
		registration.Defer(func(app contracts.Application) error {
			if _, err := defaultStore(app); err != nil {
				return fmt.Errorf("middleware.Throttle(%q): %w", config.Name, err)
			}
			return nil
		})
	}

	return func(ctx *http.Context, next func() error) error {
		key := fmt.Sprintf("throttle:%s:%s", config.Name, config.KeyFor(ctx))

		store := config.Store
		if store == nil {
			var err error
			if store, err = stores.get(ctx.App(), defaultStore); err != nil {
				return err
			}
		}

		hits, err := hit(store, key, config.Window)
		if err != nil {
			if config.FailClosed {
				return fmt.Errorf("throttle %q: the store could not count the request: %w", config.Name, err)
			}
			// A broken store should not take the site down: the request
			// goes through unlimited, and the log says so.
			if app := ctx.App(); app != nil && app.GetLogger() != nil {
				app.GetLogger().Error("Throttle let a request through unlimited: its store failed", "limiter", config.Name, "error", err.Error())
			}
			return next()
		}

		remaining := int64(config.MaxRequests) - hits
		if remaining < 0 {
			remaining = 0
		}
		ctx.Header("X-RateLimit-Limit", fmt.Sprintf("%d", config.MaxRequests))
		ctx.Header("X-RateLimit-Remaining", fmt.Sprintf("%d", remaining))

		if hits > int64(config.MaxRequests) {
			retryAfter := int(config.Window.Seconds())
			ctx.Header("Retry-After", fmt.Sprintf("%d", retryAfter))
			return ctx.AbortWithJSON(429, map[string]any{
				"message": "Too Many Requests",
			})
		}
		return next()
	}
}

// defaultStore is the application's default cache store.
func defaultStore(app contracts.Application) (cache.Store, error) {
	if app == nil {
		return nil, fmt.Errorf("no application to resolve the default cache store from - give ThrottleConfig a Store")
	}
	manager, err := container.Resolve[*cache.Manager](app)
	if err != nil || manager == nil {
		return nil, fmt.Errorf("no cache manager for the default store - register the CacheServiceProvider, or give ThrottleConfig a Store")
	}
	return manager.Store()
}

// hit counts this request in its window. A store that does so in one step
// (cache.WindowCounter) is used for it; on any other, Add seeds the counter
// with the window's TTL and Increment then counts. That pair leaves a
// counter with no expiry when the key runs out between the two, and such a
// counter refuses every request once it passes the limit, so the shipped
// stores all implement WindowCounter.
func hit(store cache.Store, key string, window time.Duration) (int64, error) {
	if counter, ok := store.(cache.WindowCounter); ok {
		return counter.Hit(key, window)
	}
	if _, err := store.Add(key, 0, window); err != nil {
		return 0, err
	}
	return store.Increment(key, 1)
}
