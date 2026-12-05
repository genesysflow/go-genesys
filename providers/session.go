package providers

import (
	"fmt"
	"strings"

	"github.com/genesysflow/go-genesys/container"
	"github.com/genesysflow/go-genesys/contracts"
	"github.com/genesysflow/go-genesys/database"
	facadesession "github.com/genesysflow/go-genesys/facades/session"
	"github.com/genesysflow/go-genesys/session"
	"github.com/gofiber/fiber/v3"
)

// SessionServiceProvider registers session services.
type SessionServiceProvider struct {
	BaseProvider

	// Config is optional session configuration.
	Config *session.Config
}

// sessionDrivers are the drivers session.driver may name.
var sessionDrivers = []string{"memory", "file", "database", "redis"}

// Register registers the session services.
//
// An unknown session.driver, or a file driver whose directory cannot be
// made, fails the registration - and so the boot - rather than keeping
// sessions in memory.
func (p *SessionServiceProvider) Register(app contracts.Application) error {
	p.app = app
	cfg := app.GetConfig()

	// Build session config from app config or use provided config
	sessionConfig := session.DefaultConfig()

	if p.Config != nil {
		sessionConfig = *p.Config
	} else {
		// Load from config file
		if name := cfg.GetString("session.cookie"); name != "" {
			sessionConfig.CookieName = name
		}
		if path := cfg.GetString("session.path"); path != "" {
			sessionConfig.CookiePath = path
		}
		if domain := cfg.GetString("session.domain"); domain != "" {
			sessionConfig.CookieDomain = domain
		}
		if cfg.Has("session.secure") {
			sessionConfig.CookieSecure = cfg.GetBool("session.secure")
		}
		if cfg.Has("session.http_only") {
			sessionConfig.CookieHTTPOnly = cfg.GetBool("session.http_only")
		}
		if sameSite := cfg.GetString("session.same_site"); sameSite != "" {
			sessionConfig.CookieSameSite = sameSite
		}
		if driver := cfg.GetString("session.driver"); driver != "" {
			sessionConfig.Storage = driver
		}
		if files := cfg.GetString("session.files"); files != "" {
			sessionConfig.Path = basePathFor(app, files)
		}
		if table := cfg.GetString("session.table"); table != "" {
			sessionConfig.Table = table
		}
	}

	if sessionConfig.CustomStorage == nil {
		switch sessionConfig.Storage {
		case "memory", "", "redis", "database":
		case "file":
			// session.NewManager falls back to memory when the directory
			// cannot be made, and every session is then lost on restart
			// without a word; made here, the failure stops the boot.
			path := sessionConfig.Path
			if path == "" {
				path = "storage/sessions"
			}
			storage, err := session.NewFileStorage(path)
			if err != nil {
				return err
			}
			sessionConfig.CustomStorage = storage
		default:
			// An unknown driver used to mean memory: sessions that do
			// not survive a restart or reach a second instance.
			return fmt.Errorf("session: session.driver is %q, which is not a session driver (one of %s)",
				sessionConfig.Storage, strings.Join(sessionDrivers, ", "))
		}
	}

	// The redis driver connects from session.redis.* config.
	if sessionConfig.Storage == "redis" && sessionConfig.CustomStorage == nil {
		sessionConfig.CustomStorage = session.NewRedisStorage(session.RedisStorageConfig{
			Addr:     cfg.GetString("session.redis.addr"),
			Password: cfg.GetString("session.redis.password"),
			DB:       cfg.GetInt("session.redis.db"),
			Prefix:   cfg.GetString("session.redis.prefix"),
		})
	}

	// The database driver needs a live connection, which is only available
	// after the DatabaseServiceProvider boots; resolve it lazily.
	if sessionConfig.Storage == "database" && sessionConfig.CustomStorage == nil {
		table := sessionConfig.Table
		sessionConfig.CustomStorage = session.NewLazyStorage(func() (fiber.Storage, error) {
			dbManager, err := container.Resolve[*database.Manager](app)
			if err != nil {
				return nil, fmt.Errorf("session: database driver requires the DatabaseServiceProvider: %w", err)
			}
			conn := dbManager.Connection()
			return session.NewDatabaseStorage(conn.Driver(), conn, table), nil
		})
	}

	// A session cookie sent over plain http is readable by anyone on the
	// network path and replayable as the account. That is a deployment
	// mistake rather than a code one, so it is reported loudly rather
	// than refused - an internal http-only service is unusual but real.
	if app.IsProduction() && !sessionConfig.CookieSecure {
		if logger := app.GetLogger(); logger != nil {
			logger.Warn("session cookies are not Secure in production: they will travel over plain http and can be replayed as the account (set session.secure)")
		}
	}

	manager := session.NewManager(sessionConfig)
	app.InstanceType(manager)
	app.BindValue("session", manager)
	app.BindValue("session.manager", manager)
	facadesession.SetInstance(manager)

	return nil
}

// Boot bootstraps the session services.
func (p *SessionServiceProvider) Boot(app contracts.Application) error {
	return nil
}

// Provides returns the services this provider registers.
func (p *SessionServiceProvider) Provides() []string {
	return []string{
		"session",
		"session.manager",
	}
}
