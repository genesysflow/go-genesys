package providers

import (
	"fmt"

	"github.com/genesysflow/go-genesys/auth"
	"github.com/genesysflow/go-genesys/container"
	"github.com/genesysflow/go-genesys/contracts"
	"github.com/genesysflow/go-genesys/database"
	facadeauth "github.com/genesysflow/go-genesys/facades/auth"
	facadegate "github.com/genesysflow/go-genesys/facades/gate"
)

// AuthServiceProvider registers authentication guards and the gate.
//
// Applications supply a UserProvider (usually auth.NewORMUserProvider[User]())
// and choose which guards to enable - with the builder,
// genesys.Configure().WithAuth(auth.NewORMUserProvider[models.User]()).
//
// The guards: auth.GuardWeb ("web", sessions), auth.GuardAPI ("api", the
// user provider's own API token, when it implements
// auth.TokenUserProvider), and auth.GuardSanctum ("sanctum", personal
// access tokens, once a database is available).
type AuthServiceProvider struct {
	BaseProvider

	// UserProvider retrieves users for the guards. Required for the
	// session guard; also used by the token guard when it implements
	// auth.TokenUserProvider.
	UserProvider auth.UserProvider

	// DefaultGuard is the default guard name (default "web").
	DefaultGuard string

	// DisableSessionGuard skips registering the "web" session guard.
	DisableSessionGuard bool

	// DisableTokenGuard skips registering the token guards: "api" and
	// "sanctum".
	DisableTokenGuard bool

	// TokensTable overrides the personal access token table name
	// (default "personal_access_tokens").
	TokensTable string
}

// Register registers the auth services.
func (p *AuthServiceProvider) Register(app contracts.Application) error {
	p.app = app

	manager := auth.NewManager()
	gate := auth.NewGate()

	if p.UserProvider != nil {
		if !p.DisableSessionGuard {
			manager.RegisterGuard(auth.GuardWeb, auth.NewSessionGuard(auth.GuardWeb, p.UserProvider))
		}
		if tokenProvider, ok := p.UserProvider.(auth.TokenUserProvider); ok && !p.DisableTokenGuard {
			manager.RegisterGuard(auth.GuardAPI, auth.NewTokenGuard(auth.GuardAPI, tokenProvider))
		}
	}
	if p.DefaultGuard != "" {
		manager.SetDefaultGuard(p.DefaultGuard)
	}

	app.InstanceType(manager)
	app.InstanceType(gate)
	app.BindValue("auth", manager)
	app.BindValue("gate", gate)
	facadeauth.SetInstance(manager)
	facadegate.SetInstance(gate)

	return nil
}

// Boot wires the personal access token repository, which needs a
// database connection and therefore cannot be built at register time.
//
// A DefaultGuard no provider registers - checked once every provider has
// booted, so a guard an application provider adds counts - stops the
// boot: every request asking for the default guard would otherwise 500.
func (p *AuthServiceProvider) Boot(app contracts.Application) error {
	p.bootTokens(app)

	if p.DefaultGuard == "" {
		return nil
	}
	return afterBoot(app, func(app contracts.Application) error {
		authManager, err := container.Resolve[*auth.Manager](app)
		if err != nil {
			return nil
		}
		if err := authManager.CheckDefault(); err != nil {
			return fmt.Errorf("auth: DefaultGuard: %w", err)
		}
		return nil
	})
}

// bootTokens registers the token repository and the sanctum guard when
// there is a database to keep the tokens in.
func (p *AuthServiceProvider) bootTokens(app contracts.Application) {
	manager, err := container.Resolve[*database.Manager](app)
	if err != nil {
		// No database configured: token authentication is simply not
		// available, which is not an error for a session-only app.
		return
	}

	conn := manager.Connection()
	if conn.Error() != nil {
		// No usable database, so no token repository. That is not an
		// error for an application that authenticates with sessions
		// only; anything resolving the repository will say so.
		return
	}

	repository := auth.NewTokenRepository(conn.Driver(), conn, p.TokensTable)
	app.InstanceType(repository)
	app.BindValue("auth.tokens", repository)

	if p.UserProvider != nil && !p.DisableTokenGuard {
		if authManager, err := container.Resolve[*auth.Manager](app); err == nil {
			authManager.RegisterGuard(auth.GuardSanctum, auth.NewPersonalAccessTokenGuard(auth.GuardSanctum, repository, p.UserProvider))
		}
	}
}

// Provides returns the services this provider registers.
func (p *AuthServiceProvider) Provides() []string {
	return []string{
		"auth",
		"auth.tokens",
		"gate",
	}
}
