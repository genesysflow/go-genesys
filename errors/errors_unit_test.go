package errors_test

import (
	"fmt"
	"testing"

	goerrors "errors"

	"github.com/genesysflow/go-genesys/contracts"
	frameworkerrors "github.com/genesysflow/go-genesys/errors"
	"github.com/genesysflow/go-genesys/testutil"
	"github.com/genesysflow/go-genesys/validation"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHTTPErrorConstructors(t *testing.T) {
	cases := []struct {
		err      interface{ StatusCode() int }
		expected int
	}{
		{frameworkerrors.BadRequest("x"), 400},
		{frameworkerrors.Unauthorized(), 401},
		{frameworkerrors.Forbidden(), 403},
		{frameworkerrors.NotFound(), 404},
		{frameworkerrors.MethodNotAllowed(), 405},
		{frameworkerrors.Conflict("x"), 409},
		{frameworkerrors.UnprocessableEntity("x"), 422},
		{frameworkerrors.TooManyRequests(), 429},
		{frameworkerrors.InternalServerError("x"), 500},
		{frameworkerrors.ServiceUnavailable(), 503},
		{frameworkerrors.HTTPError(418, "teapot"), 418},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.expected, tc.err.StatusCode())
	}
}

func TestWrappedHTTPErrorsKeepStatus(t *testing.T) {
	wrapped := fmt.Errorf("loading user: %w", frameworkerrors.NotFound("User missing"))

	var httpErr interface{ StatusCode() int }
	require.True(t, goerrors.As(wrapped, &httpErr))
	assert.Equal(t, 404, httpErr.StatusCode())
}

func TestWithStackCapturesOnce(t *testing.T) {
	assert.Nil(t, frameworkerrors.WithStack(nil))

	base := goerrors.New("boom")
	traced := frameworkerrors.WithStack(base)

	var withStack interface{ Stack() string }
	require.True(t, goerrors.As(traced, &withStack))
	assert.Contains(t, withStack.Stack(), "goroutine")
	assert.ErrorIs(t, traced, base)

	// Re-wrapping keeps the original capture instead of re-capturing.
	again := frameworkerrors.WithStack(traced)
	assert.Same(t, traced, again)
}

func TestValidationErrorShape(t *testing.T) {
	verr := frameworkerrors.NewValidationError(map[string][]string{
		"email": {"Email is required"},
	})
	assert.Equal(t, "The given data was invalid.", verr.Error())
	assert.Equal(t, 422, verr.StatusCode())
	assert.Equal(t, []string{"Email is required"}, verr.Errors["email"])
}

func TestReportersAndDontReport(t *testing.T) {
	handler := frameworkerrors.NewHandler()

	var reported []error
	handler.AddReporter(func(err error, _ contracts.Context) {
		reported = append(reported, err)
	})

	boom := goerrors.New("boom")
	handler.Report(boom)
	require.Len(t, reported, 1)
	assert.ErrorIs(t, reported[0], boom)

	ignored := goerrors.New("ignore me")
	handler.DontReport(ignored)
	assert.False(t, handler.ShouldReport(ignored))
	assert.True(t, handler.ShouldReport(goerrors.New("report me")))
}

// StatusCode answers with the status Render would use, so a request log
// and the response agree.
func TestStatusCode(t *testing.T) {
	bag := validation.NewValidationErrors()
	bag.Add("email", "Email is required")

	cases := []struct {
		name string
		err  error
		want int
	}{
		{"no error", nil, 200},
		{"plain error", goerrors.New("boom"), 500},
		{"http error", frameworkerrors.NotFound(), 404},
		{"wrapped http error", fmt.Errorf("loading: %w", frameworkerrors.Forbidden()), 403},
		{"fiber error", fiber.NewError(fiber.StatusTeapot, "tea"), 418},
		{"validation error", frameworkerrors.NewValidationError(map[string][]string{"a": {"b"}}), 422},
		{"validator error bag", bag, 422},
		{"empty error bag", validation.NewValidationErrors(), 500},
		{"error bag wrapped in an explicit status", frameworkerrors.BadRequest("bad", bag), 400},
		{"outermost explicit status wins", frameworkerrors.BadRequest("bad", fiber.ErrNotFound), 400},
		{"outermost fiber status wins", fmt.Errorf("x: %w", fiber.NewError(409, fmt.Sprint(frameworkerrors.NotFound()))), 409},
		{"joined errors", goerrors.Join(goerrors.New("plain"), frameworkerrors.Forbidden()), 403},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, frameworkerrors.StatusCode(tc.err))
		})
	}
}

// The validator's own error bag - what ctx.Validate returns - is a
// validation failure just as a form request's error is, with its messages
// intact.
func TestAsValidationErrorAcceptsTheValidatorsErrorBag(t *testing.T) {
	bag := validation.NewValidationErrors()
	bag.Add("email", "Email is required")

	verr, ok := frameworkerrors.AsValidationError(fmt.Errorf("store: %w", bag))
	require.True(t, ok)
	assert.Equal(t, []string{"Email is required"}, verr.Errors["email"])
	assert.Equal(t, 422, verr.StatusCode())

	_, ok = frameworkerrors.AsValidationError(goerrors.New("boom"))
	assert.False(t, ok)
}

// A client error is reported at info level; only a server error is an
// error.
func TestReportLevelFollowsTheStatus(t *testing.T) {
	logger := &testutil.MockLogger{}
	handler := frameworkerrors.NewHandler(frameworkerrors.Config{Logger: logger})

	handler.Report(frameworkerrors.NotFound())
	handler.Report(frameworkerrors.NewValidationError(map[string][]string{"a": {"b"}}))
	handler.Report(goerrors.New("database is down"))

	assert.Equal(t, []string{
		"INFO: Error occurred",
		"INFO: Error occurred",
		"ERROR: Error occurred",
	}, logger.Messages)
}
