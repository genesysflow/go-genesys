# Error Handling

## Returning HTTP errors

Handlers return errors; the framework error handler renders them:

```go
import "github.com/genesysflow/go-genesys/errors"

return errors.NotFound("User not found")            // 404
return errors.Unauthorized()                        // 401
return errors.Forbidden("This action is unauthorized.")
return errors.UnprocessableEntity("Cannot process")
return errors.BadRequest("Invalid cursor", err)     // wraps the cause
```

Wrapped errors keep their status: `fmt.Errorf("loading user: %w", errors.NotFound())`
still renders as 404.

## Content negotiation

- API clients (`Accept: application/json`, AJAX) receive JSON:
  `{"success": false, "error": "...", "status": 404}`
- Browsers (`Accept: text/html`) receive a styled HTML error page.

## Validation errors

A validation failure renders as Laravel's 422 shape for API clients:

```json
{"message": "The given data was invalid.", "errors": {"email": ["..."]}}
```

That covers both forms a failure takes: the `*errors.ValidationError` a
form request (`http.ValidateRequest`) returns, and the error bag
`ctx.Validate` returns, so a handler can hand either straight back:

```go
if err := ctx.Validate(&input); err != nil {
    return err // 422 for API clients; back to the form for browsers
}
```

A browser submitting a form is redirected back to it with the messages
and its input flashed, as with a form request.

## Debug mode

With `APP_DEBUG=true`, responses include the underlying error and a stack
trace (captured at the point of failure when the error was wrapped with
`errors.WithStack`). In production both are logged, never returned —
internal error text routinely leaks SQL, paths, and hostnames.

## Reporting

Every reported error is logged with its path, method and client IP.
Server errors (5xx, and any error without a status) are logged at error
level; client errors (4xx: not found, unauthorized, failed validation)
at info level, so the probes and typos every public site attracts stay
visible without burying the failures someone has to act on. Custom
reporters receive both.

```go
handler.AddReporter(func(err error, ctx contracts.Context) {
    sentry.Capture(err)
})
handler.DontReport(context.Canceled)
```

Panics in handlers are recovered by the recovery middleware, logged with
the panicking stack, and rendered as 500s.
