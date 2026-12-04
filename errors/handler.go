// Package errors provides error handling and panic recovery.
package errors

import (
	goerrors "errors"
	"fmt"
	"html/template"
	"net/http"
	"runtime/debug"

	"github.com/genesysflow/go-genesys/contracts"
	"github.com/gofiber/fiber/v3"
)

// Handler handles errors and panics.
type Handler struct {
	logger     contracts.Logger
	debug      bool
	dontReport []error
	reporters  []Reporter
}

// Reporter is a function that reports errors.
type Reporter func(err error, ctx contracts.Context)

// Config holds error handler configuration.
type Config struct {
	Debug      bool
	Logger     contracts.Logger
	DontReport []error
}

// NewHandler creates a new error handler.
func NewHandler(config ...Config) *Handler {
	h := &Handler{
		dontReport: make([]error, 0),
		reporters:  make([]Reporter, 0),
	}

	if len(config) > 0 {
		h.debug = config[0].Debug
		h.logger = config[0].Logger
		h.dontReport = config[0].DontReport
	}

	return h
}

// SetLogger sets the logger.
func (h *Handler) SetLogger(logger contracts.Logger) {
	h.logger = logger
}

// SetDebug sets debug mode.
func (h *Handler) SetDebug(debug bool) {
	h.debug = debug
}

// AddReporter adds an error reporter.
func (h *Handler) AddReporter(reporter Reporter) {
	h.reporters = append(h.reporters, reporter)
}

// DontReport adds errors that should not be reported.
func (h *Handler) DontReport(errs ...error) {
	h.dontReport = append(h.dontReport, errs...)
}

// Handle handles an error.
func (h *Handler) Handle(ctx contracts.Context, err error) error {
	if h.ShouldReport(err) {
		h.Report(err, ctx)
	}
	return h.Render(ctx, err)
}

// Report reports an error for logging.
func (h *Handler) Report(err error, ctx ...contracts.Context) {
	if h.logger != nil {
		fields := map[string]any{
			"error": err.Error(),
		}

		if len(ctx) > 0 && ctx[0] != nil {
			fields["path"] = ctx[0].Request().Path()
			fields["method"] = ctx[0].Request().Method()
			fields["ip"] = ctx[0].Request().IP()
		}

		// A 4xx is the client's mistake, not the application's: a bot
		// probing for /wp-login.php, an expired link, a form filled in
		// wrong. Logging those at error level buries the failures someone
		// has to act on and makes the error rate meaningless, so they are
		// logged at info - still in the default log, but out of the
		// error stream.
		logger := h.logger.WithFields(fields)
		if StatusCode(err) < http.StatusInternalServerError {
			logger.Info("Error occurred")
		} else {
			logger.Error("Error occurred")
		}
	}

	// Call custom reporters
	for _, reporter := range h.reporters {
		if len(ctx) > 0 {
			reporter(err, ctx[0])
		} else {
			reporter(err, nil)
		}
	}
}

// ShouldReport determines if the error should be reported.
func (h *Handler) ShouldReport(err error) bool {
	for _, dontReport := range h.dontReport {
		if err == dontReport {
			return false
		}
	}
	return true
}

// wantsJSON reports whether the client should receive a JSON error body.
// API clients (Accept: application/json, AJAX) get JSON; browsers get HTML.
func wantsJSON(ctx contracts.Context) bool {
	req := ctx.Request()
	if req == nil {
		return true
	}
	if req.IsJSON() || req.IsAjax() {
		return true
	}
	// No Accept preference at all: keep the JSON default for API-first apps.
	return !req.Accepts("text/html")
}

// Render renders an error response.
func (h *Handler) Render(ctx contracts.Context, err error) error {
	// Validation errors render in Laravel's 422 shape with per-field messages.
	if validationErr, ok := AsValidationError(err); ok {
		return ctx.Status(validationErr.StatusCode()).JSONResponse(map[string]any{
			"message": validationErr.Message,
			"errors":  validationErr.Errors,
		})
	}

	code := http.StatusInternalServerError
	message := "Internal Server Error"

	// The chain is searched, not just the error itself, so an error that
	// has been wrapped — for a stack annotation, or by any caller using
	// %w — is still classified by its status instead of collapsing to a
	// generic 500.
	if explicitCode, explicitMessage, ok := ExplicitStatus(err); ok {
		code, message = explicitCode, explicitMessage
	}

	if !wantsJSON(ctx) {
		return h.renderHTML(ctx, code, message, err)
	}

	// Build response. "message" repeats "error" under the key the
	// validation shape uses, so a client can read one key from every
	// error the API returns.
	response := map[string]any{
		"success": false,
		"error":   message,
		"message": message,
		"status":  code,
	}

	// Include the underlying error in debug mode only: it routinely
	// discloses internals (SQL text, filesystem layout, dependency
	// versions) that must not reach a client in production. The stack is
	// for a server error alone - a 404 or a 403 is the client's mistake,
	// and the stack of the code that refused it says nothing about it.
	if h.debug {
		response["exception"] = err.Error()
		if code >= http.StatusInternalServerError {
			response["stack"] = stackFor(err)
		}
	}

	return ctx.Status(code).JSONResponse(response)
}

// renderHTML renders a browser-friendly error page. Debug mode adds the
// underlying error and stack trace; production shows only the status.
func (h *Handler) renderHTML(ctx contracts.Context, code int, message string, err error) error {
	var debugSection string
	if h.debug {
		// As with JSON: the stack only for a server error.
		var stack string
		if code >= http.StatusInternalServerError {
			stack = fmt.Sprintf(`<pre>%s</pre>`, template.HTMLEscapeString(stackFor(err)))
		}
		debugSection = fmt.Sprintf(
			`<section class="debug"><h2>%s</h2>%s</section>`,
			template.HTMLEscapeString(err.Error()),
			stack,
		)
	}

	page := fmt.Sprintf(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>%d — %s</title>
<style>
body{font-family:ui-sans-serif,system-ui,sans-serif;background:#f8fafc;color:#1e293b;display:flex;min-height:100vh;align-items:center;justify-content:center;margin:0}
main{max-width:56rem;padding:2rem;width:100%%}
.status{display:flex;align-items:center;gap:1rem;justify-content:center}
.code{font-size:2rem;font-weight:700;color:#64748b;border-right:1px solid #cbd5e1;padding-right:1rem}
.message{font-size:1.25rem;color:#334155}
.debug{margin-top:2rem;background:#0f172a;color:#e2e8f0;border-radius:.5rem;padding:1.5rem;overflow-x:auto}
.debug h2{margin:0 0 1rem;font-size:1rem;color:#f87171}
.debug pre{margin:0;font-size:.8rem;line-height:1.5;white-space:pre-wrap}
</style>
</head>
<body>
<main>
<div class="status"><span class="code">%d</span><span class="message">%s</span></div>
%s
</main>
</body>
</html>`,
		code, template.HTMLEscapeString(message),
		code, template.HTMLEscapeString(message),
		debugSection,
	)

	ctx.Status(code)
	return ctx.HTML(page)
}

// stackFor returns the stack captured when the error was raised, falling back
// to the current stack.
//
// debug.Stack() called here would describe the error handler itself — frames
// leading into Render — rather than where the failure happened, which is
// exactly the information the reader needs.
func stackFor(err error) string {
	var traced interface{ Stack() string }
	if goerrors.As(err, &traced) {
		return traced.Stack()
	}
	return string(debug.Stack())
}

// tracedError couples an error with the stack captured at the point it was
// raised.
type tracedError struct {
	err   error
	stack string
}

func (e *tracedError) Error() string { return e.err.Error() }
func (e *tracedError) Unwrap() error { return e.err }
func (e *tracedError) Stack() string { return e.stack }

// WithStack annotates err with the caller's stack so that a later Render or
// Report can show where the failure originated.
func WithStack(err error) error {
	if err == nil {
		return nil
	}
	var existing interface{ Stack() string }
	if goerrors.As(err, &existing) {
		return err
	}
	return &tracedError{err: err, stack: string(debug.Stack())}
}

// RecoverMiddleware creates a panic recovery middleware.
func (h *Handler) RecoverMiddleware() contracts.MiddlewareFunc {
	return func(ctx contracts.Context, next func() error) error {
		defer func() {
			if r := recover(); r != nil {
				// Captured inside the deferred function, so the frames still
				// describe the panicking call rather than the recovery site.
				stack := string(debug.Stack())

				var err error
				switch v := r.(type) {
				case error:
					err = v
				case string:
					err = fmt.Errorf("%s", v)
				default:
					err = fmt.Errorf("%v", v)
				}

				// Log the panic
				if h.logger != nil {
					h.logger.Error("Panic recovered",
						"error", err.Error(),
						"stack", stack,
						"path", ctx.Request().Path(),
						"method", ctx.Request().Method(),
					)
				}

				// Render error response
				h.Render(ctx, &tracedError{
					err: contracts.NewHTTPError(
						http.StatusInternalServerError,
						"Internal Server Error",
						err,
					),
					stack: stack,
				})
			}
		}()

		return next()
	}
}

// HTTPError is a convenience function to create HTTP errors.
func HTTPError(code int, message string, err ...error) contracts.HTTPError {
	return contracts.NewHTTPError(code, message, err...)
}

// BadRequest creates a 400 Bad Request error.
func BadRequest(message string, err ...error) contracts.HTTPError {
	return contracts.NewHTTPError(http.StatusBadRequest, message, err...)
}

// Unauthorized creates a 401 Unauthorized error.
func Unauthorized(message ...string) contracts.HTTPError {
	msg := "Unauthorized"
	if len(message) > 0 {
		msg = message[0]
	}
	return contracts.NewHTTPError(http.StatusUnauthorized, msg)
}

// Forbidden creates a 403 Forbidden error.
func Forbidden(message ...string) contracts.HTTPError {
	msg := "Forbidden"
	if len(message) > 0 {
		msg = message[0]
	}
	return contracts.NewHTTPError(http.StatusForbidden, msg)
}

// NotFound creates a 404 Not Found error.
func NotFound(message ...string) contracts.HTTPError {
	msg := "Not Found"
	if len(message) > 0 {
		msg = message[0]
	}
	return contracts.NewHTTPError(http.StatusNotFound, msg)
}

// MethodNotAllowed creates a 405 Method Not Allowed error.
func MethodNotAllowed(message ...string) contracts.HTTPError {
	msg := "Method Not Allowed"
	if len(message) > 0 {
		msg = message[0]
	}
	return contracts.NewHTTPError(http.StatusMethodNotAllowed, msg)
}

// Conflict creates a 409 Conflict error.
func Conflict(message string, err ...error) contracts.HTTPError {
	return contracts.NewHTTPError(http.StatusConflict, message, err...)
}

// UnprocessableEntity creates a 422 Unprocessable Entity error.
func UnprocessableEntity(message string, err ...error) contracts.HTTPError {
	return contracts.NewHTTPError(http.StatusUnprocessableEntity, message, err...)
}

// TooManyRequests creates a 429 Too Many Requests error.
func TooManyRequests(message ...string) contracts.HTTPError {
	msg := "Too Many Requests"
	if len(message) > 0 {
		msg = message[0]
	}
	return contracts.NewHTTPError(http.StatusTooManyRequests, msg)
}

// InternalServerError creates a 500 Internal Server Error error.
func InternalServerError(message string, err ...error) contracts.HTTPError {
	return contracts.NewHTTPError(http.StatusInternalServerError, message, err...)
}

// ServiceUnavailable creates a 503 Service Unavailable error.
func ServiceUnavailable(message ...string) contracts.HTTPError {
	msg := "Service Unavailable"
	if len(message) > 0 {
		msg = message[0]
	}
	return contracts.NewHTTPError(http.StatusServiceUnavailable, msg)
}

// StatusCode reports the HTTP status an error is answered with: what it
// declares through StatusCode() or a *fiber.Error code, 422 for a
// validation failure, and 500 for anything else.
func StatusCode(err error) int {
	if err == nil {
		return http.StatusOK
	}
	if _, ok := AsValidationError(err); ok {
		return http.StatusUnprocessableEntity
	}

	if code, _, ok := ExplicitStatus(err); ok {
		return code
	}
	return http.StatusInternalServerError
}

// ExplicitStatus finds the status and client-facing message an error
// declares - through contracts.HTTPError or a *fiber.Error - searching
// its chain the way errors.As does.
//
// When the chain holds more than one, the outermost wins: in
// errors.BadRequest("bad cursor", fiber.ErrNotFound) the handler chose
// 400, and the 404 is only the cause it recorded. Every renderer and the
// request log use this, so they agree on what a request was answered
// with.
func ExplicitStatus(err error) (code int, message string, ok bool) {
	for err != nil {
		switch e := err.(type) {
		case contracts.HTTPError:
			return e.StatusCode(), e.Message(), true
		case *fiber.Error:
			return e.Code, e.Message, true
		}
		switch e := err.(type) {
		case interface{ Unwrap() error }:
			err = e.Unwrap()
		case interface{ Unwrap() []error }:
			for _, inner := range e.Unwrap() {
				if code, message, ok := ExplicitStatus(inner); ok {
					return code, message, true
				}
			}
			return 0, "", false
		default:
			return 0, "", false
		}
	}
	return 0, "", false
}

// AsValidationError reports whether err is a validation failure and
// returns it as a *ValidationError.
//
// It accepts both shapes a failure arrives in: the *ValidationError a
// form request produces, and the error bag the validator returns - what
// ctx.Validate hands back, and what a handler naturally returns as-is.
// Treating only the first as a validation failure answered the second
// with a 500 and threw its messages away.
//
// An error bag wrapped in an explicit HTTP error - errors.BadRequest
// with the bag as its cause, say - is not treated as one: the handler
// chose that status and message, and they are what the client gets.
func AsValidationError(err error) (*ValidationError, bool) {
	var validationErr *ValidationError
	if goerrors.As(err, &validationErr) {
		return validationErr, true
	}
	var bag contracts.ValidationErrors
	if !goerrors.As(err, &bag) || bag.IsEmpty() {
		return nil, false
	}
	if _, _, explicit := ExplicitStatus(err); explicit {
		return nil, false
	}
	return NewValidationError(bag.All()), true
}

// ValidationError represents a validation error with field errors.
type ValidationError struct {
	Message string              `json:"message"`
	Errors  map[string][]string `json:"errors"`
}

// NewValidationError creates a new validation error.
func NewValidationError(errors map[string][]string) *ValidationError {
	return &ValidationError{
		Message: "The given data was invalid.",
		Errors:  errors,
	}
}

// Error implements the error interface.
func (e *ValidationError) Error() string {
	return e.Message
}

// StatusCode returns the HTTP status code.
func (e *ValidationError) StatusCode() int {
	return http.StatusUnprocessableEntity
}
