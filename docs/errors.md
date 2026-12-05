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

- API clients (`Accept: application/json`, AJAX) receive JSON (below).
- Browsers (`Accept: text/html`) receive a styled HTML error page.

An error a handler returns reaches an API client in one of two JSON
shapes. Every error except a failed validation:

```json
{"success": false, "error": "User not found", "message": "User not found", "status": 404}
```

A failed validation, Laravel's 422 shape (see below):

```json
{"message": "The given data was invalid.", "errors": {"email": ["..."]}}
```

`message` is in both, so a client can show `message` whatever went wrong;
`error` and `status` remain for clients that read them. A few middleware
answer for themselves before a handler runs, with
`{"error": "...", "message": "..."}` and no `status`: a CSRF mismatch
(403), the rate limiter (429), the request timeout (408), and a panic
when no error handler is bound (500). `middleware.Throttle`'s 429 is
`{"message": "Too Many Requests"}`. The helpers that write an error
themselves carry `message` too: `Controller.Error`
(`{"success": false, "error": ..., "message": ...}`, with `errors` when
given), and `ctx.BadRequest`, `ctx.Unauthorized`, `ctx.Forbidden`,
`ctx.NotFound`, `ctx.InternalServerError` and `ctx.AbortWithError`
(`{"error": ..., "message": ...}`).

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

With `APP_DEBUG=true`, responses include the underlying error
(`exception` in JSON) and, for a server error (5xx), a stack trace
(`stack`, captured at the point of failure when the error was wrapped with
`errors.WithStack`). A client error - a 404, a 403 - carries no stack: it
would show the code that refused the request, which says nothing about
it. In production neither is returned, only logged — internal error text
routinely leaks SQL, paths, and hostnames.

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
