package errors_test

import (
	"io"
	"net/http/httptest"
	"testing"

	goerrors "errors"

	frameworkerrors "github.com/genesysflow/go-genesys/errors"
	"github.com/genesysflow/go-genesys/foundation"
	genhttp "github.com/genesysflow/go-genesys/http"
	"github.com/genesysflow/go-genesys/providers"
	"github.com/genesysflow/go-genesys/testutil"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func errorKernel(t *testing.T) *genhttp.Kernel {
	t.Helper()
	app := foundation.New()
	require.NoError(t, app.Register(&providers.AppServiceProvider{}))
	require.NoError(t, app.Boot())
	k := genhttp.NewKernel(app, genhttp.KernelConfig{DisableStartupMessage: true})
	k.GET("/missing", func(ctx *genhttp.Context) error {
		return frameworkerrors.NotFound("Page not found")
	})
	k.GET("/boom", func(ctx *genhttp.Context) error {
		return goerrors.New("secret internal detail")
	})
	return k
}

func TestBrowserRequestsGetHTMLErrorPage(t *testing.T) {
	t.Setenv("APP_DEBUG", "false")
	k := errorKernel(t)

	req := httptest.NewRequest("GET", "/missing", nil)
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	resp, err := k.Fiber().Test(req, fiber.TestConfig{Timeout: 0})
	require.NoError(t, err)

	assert.Equal(t, 404, resp.StatusCode)
	assert.Contains(t, resp.Header.Get("Content-Type"), "text/html")
	body, _ := io.ReadAll(resp.Body)
	assert.Contains(t, string(body), "404")
	assert.Contains(t, string(body), "Page not found")
}

func TestAPIRequestsStillGetJSON(t *testing.T) {
	t.Setenv("APP_DEBUG", "false")
	k := errorKernel(t)

	req := httptest.NewRequest("GET", "/missing", nil)
	req.Header.Set("Accept", "application/json")
	resp, err := k.Fiber().Test(req, fiber.TestConfig{Timeout: 0})
	require.NoError(t, err)

	assert.Equal(t, 404, resp.StatusCode)
	assert.Contains(t, resp.Header.Get("Content-Type"), "application/json")
}

func TestHTMLPageHidesInternalsWithoutDebug(t *testing.T) {
	t.Setenv("APP_DEBUG", "false")
	k := errorKernel(t)

	req := httptest.NewRequest("GET", "/boom", nil)
	req.Header.Set("Accept", "text/html")
	resp, err := k.Fiber().Test(req, fiber.TestConfig{Timeout: 0})
	require.NoError(t, err)

	assert.Equal(t, 500, resp.StatusCode)
	body, _ := io.ReadAll(resp.Body)
	assert.NotContains(t, string(body), "secret internal detail")
}

func TestHTMLDebugPageShowsStack(t *testing.T) {
	t.Setenv("APP_DEBUG", "true")
	k := errorKernel(t)

	req := httptest.NewRequest("GET", "/boom", nil)
	req.Header.Set("Accept", "text/html")
	resp, err := k.Fiber().Test(req, fiber.TestConfig{Timeout: 0})
	require.NoError(t, err)

	assert.Equal(t, 500, resp.StatusCode)
	body, _ := io.ReadAll(resp.Body)
	assert.Contains(t, string(body), "secret internal detail")
	assert.Contains(t, string(body), "goroutine")
}

type signup struct {
	Email string `json:"email" validate:"required,email"`
}

func validatingHandler(ctx *genhttp.Context) error {
	var in signup
	if err := ctx.Bind(&in); err != nil {
		return err
	}
	if err := ctx.Validate(&in); err != nil {
		return err
	}
	return ctx.String("ok")
}

func assertValidationResponse(t *testing.T, k *genhttp.Kernel) {
	t.Helper()
	response := genhttp.NewTestCase(t, k).Do(genhttp.Post("/signup").
		WithJSON(map[string]string{"email": "not-an-email"}).
		WithHeader("Accept", "application/json"))

	response.AssertStatus(422)
	var body struct {
		Message string              `json:"message"`
		Errors  map[string][]string `json:"errors"`
	}
	require.NoError(t, response.JSON(&body))
	assert.Equal(t, "The given data was invalid.", body.Message)
	assert.NotEmpty(t, body.Errors["email"], "the field's messages must reach the client, under its name: %v", body.Errors)
}

// The shortest way to validate in a handler - return what ctx.Validate
// returned - answers 422 with the field messages, as a form request does,
// rather than a 500 that throws them away.
func TestReturnedValidateErrorIsA422(t *testing.T) {
	app := foundation.New()
	require.NoError(t, app.Register(&providers.AppServiceProvider{}))
	require.NoError(t, app.Register(&providers.ValidationServiceProvider{}))
	require.NoError(t, app.Boot())
	k := genhttp.NewKernel(app, genhttp.KernelConfig{DisableStartupMessage: true})
	k.POST("/signup", validatingHandler)

	assertValidationResponse(t, k)
}

// And the same without the framework error handler bound, through the
// kernel's own fallback.
func TestReturnedValidateErrorIsA422WithoutTheErrorHandler(t *testing.T) {
	app := foundation.New()
	require.NoError(t, app.Register(&providers.ValidationServiceProvider{}))
	require.NoError(t, app.Boot())
	k := genhttp.NewKernel(app, genhttp.KernelConfig{DisableStartupMessage: true})
	k.POST("/signup", validatingHandler)

	assertValidationResponse(t, k)
}

// A handler that wraps the validator's errors in an explicit HTTP error
// chose that status and message; the client gets them, not a 422.
func TestExplicitStatusAroundValidationErrorsWins(t *testing.T) {
	app := foundation.New()
	require.NoError(t, app.Register(&providers.AppServiceProvider{}))
	require.NoError(t, app.Register(&providers.ValidationServiceProvider{}))
	require.NoError(t, app.Boot())
	k := genhttp.NewKernel(app, genhttp.KernelConfig{DisableStartupMessage: true})
	k.POST("/signup", func(ctx *genhttp.Context) error {
		var in signup
		if err := ctx.Bind(&in); err != nil {
			return err
		}
		if err := ctx.Validate(&in); err != nil {
			return frameworkerrors.BadRequest("Malformed signup", err)
		}
		return ctx.String("ok")
	})

	response := genhttp.NewTestCase(t, k).Do(genhttp.Post("/signup").
		WithJSON(map[string]string{"email": "not-an-email"}).
		WithHeader("Accept", "application/json"))
	response.AssertStatus(400).AssertSee("Malformed signup")
}

// Without the framework error handler, a validation failure is still
// logged by the kernel's fallback, like any other client error.
func TestKernelFallbackLogsValidationFailures(t *testing.T) {
	logger := &testutil.MockLogger{}
	app := foundation.New()
	require.NoError(t, app.Register(&providers.ValidationServiceProvider{}))
	require.NoError(t, app.Boot())
	app.SetLogger(logger)
	k := genhttp.NewKernel(app, genhttp.KernelConfig{DisableStartupMessage: true})
	k.POST("/signup", validatingHandler)

	assertValidationResponse(t, k)
	assert.Contains(t, logger.Messages, "INFO: HTTP Error")
}

// When an error carries more than one status, the framework error
// handler, the kernel's fallback and StatusCode all answer with the
// outermost - the one the handler chose.
func TestRenderersAgreeOnTheOutermostStatus(t *testing.T) {
	boom := frameworkerrors.BadRequest("Bad cursor", fiber.ErrNotFound)
	assert.Equal(t, 400, frameworkerrors.StatusCode(boom))

	for name, withHandler := range map[string]bool{"error handler": true, "kernel fallback": false} {
		t.Run(name, func(t *testing.T) {
			app := foundation.New()
			if withHandler {
				require.NoError(t, app.Register(&providers.AppServiceProvider{}))
			}
			require.NoError(t, app.Boot())
			k := genhttp.NewKernel(app, genhttp.KernelConfig{DisableStartupMessage: true})
			k.GET("/", func(ctx *genhttp.Context) error { return boom })

			genhttp.NewTestCase(t, k).Do(genhttp.Get("/").WithHeader("Accept", "application/json")).
				AssertStatus(400).AssertSee("Bad cursor")
		})
	}
}
