package routes

import (
	"errors"
	"fmt"
	"net/url"
	"strings"

	genesysauth "github.com/genesysflow/go-genesys/auth"
	"github.com/genesysflow/go-genesys/container"
	"github.com/genesysflow/go-genesys/contracts"
	"github.com/genesysflow/go-genesys/database"
	"github.com/genesysflow/go-genesys/events"
	appauth "github.com/genesysflow/go-genesys/example/app/http/auth"
	appmail "github.com/genesysflow/go-genesys/example/app/mail"
	"github.com/genesysflow/go-genesys/example/app/models"
	"github.com/genesysflow/go-genesys/example/app/settings"
	"github.com/genesysflow/go-genesys/mail"
	"github.com/genesysflow/go-genesys/queue"
)

// services are what the controllers are built with: the session guard
// the login form signs in through, the API's token store, the password
// broker, and where publishing work goes. (Guarding routes needs none of
// them - auth.Authenticated and auth.Authorize find the guard and the
// gate themselves.)
//
// They are resolved when the routes are registered - after every
// provider has booted - so a wiring mistake stops the application at
// start-up rather than surfacing on the first request.
type services struct {
	guard     genesysauth.StatefulGuard
	tokens    *genesysauth.TokenRepository
	passwords *genesysauth.PasswordBroker
	queue     queue.Queue
	events    *events.Dispatcher
	settings  *settings.App
}

// resolveServices resolves the routes' services, panicking with the
// reason when one is missing: an application whose routes cannot be
// guarded must not start serving them unguarded.
func resolveServices(app contracts.Application) services {
	s, err := buildServices(app)
	if err != nil {
		panic("routes: " + err.Error())
	}
	return s
}

func buildServices(app contracts.Application) (services, error) {
	manager, err := container.Resolve[*genesysauth.Manager](app)
	if err != nil {
		return services{}, err
	}

	guard, err := manager.Guard(genesysauth.GuardWeb)
	if err != nil {
		return services{}, err
	}
	stateful, ok := guard.(genesysauth.StatefulGuard)
	if !ok {
		return services{}, errNotStateful
	}

	tokens, err := container.Resolve[*genesysauth.TokenRepository](app)
	if err != nil {
		return services{}, err
	}

	passwords, err := passwordBroker(app)
	if err != nil {
		return services{}, err
	}

	appSettings, err := container.Resolve[*settings.App](app)
	if err != nil {
		return services{}, err
	}

	s := services{
		guard:     stateful,
		tokens:    tokens,
		passwords: passwords,
		settings:  appSettings,
	}

	// Neither is required: without them, publishing simply does less.
	s.events, _ = container.Resolve[*events.Dispatcher](app)
	if manager, err := container.Resolve[*queue.Manager](app); err == nil {
		s.queue, _ = manager.Connection()
	}

	return s, nil
}

// passwordBroker builds the reset-token broker over the application's
// database connection.
func passwordBroker(app contracts.Application) (*genesysauth.PasswordBroker, error) {
	manager, err := container.Resolve[*database.Manager](app)
	if err != nil {
		return nil, err
	}

	connection := manager.Connection()
	if err := connection.Error(); err != nil {
		return nil, fmt.Errorf("%w: %w", errNoConnection, err)
	}

	return genesysauth.NewPasswordBroker(connection.Driver(), connection, ""), nil
}

// authController is the scaffolded authentication controller, wired to
// this application's user model and mail.
func authController(s services) *appauth.Controller {
	return &appauth.Controller{
		Guard: s.guard,
		Users: genesysauth.NewORMUserProvider[models.User](),
		Home:  "/posts",
		Create: func(req *appauth.RegisterRequest, hashedPassword string) (genesysauth.Authenticatable, error) {
			user := &models.User{
				Name:      req.Name,
				Email:     req.Email,
				Password:  hashedPassword,
				Birthdate: "1970-01-01",
				Role:      "author",
			}
			if err := database.Create(user); err != nil {
				return nil, err
			}

			// A greeting, sent as a mailable rather than assembled here.
			// A failure to greet is not a failure to register.
			_ = mail.SendDefault(&appmail.Welcome{Name: user.Name, Email: user.Email})

			return user, nil
		},
		Passwords: s.passwords,
		SendLink: func(email, token string) error {
			return mail.SendDefault(&appmail.ResetLink{
				Email: email,
				URL: fmt.Sprintf("%s/reset-password?token=%s&email=%s",
					strings.TrimRight(s.settings.URL, "/"),
					url.QueryEscape(token), url.QueryEscape(email)),
			})
		},
		UpdatePassword: func(user genesysauth.Authenticatable, hashedPassword string) error {
			account, ok := models.AsUser(user)
			if !ok {
				return errNotOurUser
			}
			account.Password = hashedPassword
			return database.Update(account)
		},
	}
}

// errNotStateful is returned when the web guard cannot log users in.
var errNotStateful = errors.New("the web guard cannot log users in")

// errNoConnection is returned when the database is not configured.
var errNoConnection = errors.New("no database connection for password resets")

// errNotOurUser is returned when a reset lands on a user this
// application did not create.
var errNotOurUser = errors.New("the reset user is not a models.User")
