package http

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/url"
	"strings"

	"github.com/genesysflow/go-genesys/contracts"
	"github.com/gofiber/fiber/v3"
)

// Response wraps Fiber's response to provide a Laravel-like API.
type Response struct {
	ctx  fiber.Ctx
	sent bool
}

// NewResponse creates a new Response wrapper.
func NewResponse(ctx fiber.Ctx) *Response {
	return &Response{
		ctx: ctx,
	}
}

// FiberCtx returns the underlying Fiber context.
func (r *Response) FiberCtx() fiber.Ctx {
	return r.ctx
}

// Status sets the HTTP status code.
func (r *Response) Status(code int) contracts.Response {
	r.ctx.Status(code)
	return r
}

// Header sets a response header.
func (r *Response) Header(key, value string) contracts.Response {
	r.ctx.Set(key, value)
	return r
}

// Headers sets multiple response headers.
func (r *Response) Headers(headers map[string]string) contracts.Response {
	for key, value := range headers {
		r.ctx.Set(key, value)
	}
	return r
}

// Cookie sets a cookie.
func (r *Response) Cookie(cookie *contracts.Cookie) contracts.Response {
	r.ctx.Cookie(&fiber.Cookie{
		Name:     cookie.Name,
		Value:    cookie.Value,
		Path:     cookie.Path,
		Domain:   cookie.Domain,
		MaxAge:   cookie.MaxAge,
		Secure:   cookie.Secure,
		HTTPOnly: cookie.HTTPOnly,
		SameSite: cookie.SameSite,
	})
	return r
}

// ClearCookie clears a cookie.
func (r *Response) ClearCookie(name string) contracts.Response {
	r.ctx.ClearCookie(name)
	return r
}

// Body sends a response body.
func (r *Response) Body(body []byte) error {
	r.sent = true
	return r.ctx.Send(body)
}

// String sends a string response.
func (r *Response) String(s string) error {
	r.sent = true
	return r.ctx.SendString(s)
}

// JSON sends a JSON response.
func (r *Response) JSON(v any) error {
	r.sent = true
	return r.ctx.JSON(v, fiber.MIMEApplicationJSON)
}

// PrettyJSON sends a pretty-printed JSON response.
func (r *Response) PrettyJSON(v any) error {
	r.sent = true
	r.ctx.Set("Content-Type", "application/json")
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return r.ctx.Send(data)
}

// JSONP sends a JSONP response.
func (r *Response) JSONP(v any, callback string) error {
	r.sent = true
	return r.ctx.JSONP(v, callback)
}

// XML sends an XML response.
func (r *Response) XML(v any) error {
	r.sent = true
	r.ctx.Set("Content-Type", "application/xml")
	data, err := xml.Marshal(v)
	if err != nil {
		return err
	}
	return r.ctx.Send(data)
}

// HTML sends an HTML response.
func (r *Response) HTML(html string) error {
	r.sent = true
	r.ctx.Set("Content-Type", "text/html; charset=utf-8")
	return r.ctx.SendString(html)
}

// File sends a file response.
func (r *Response) File(path string) error {
	r.sent = true
	return r.ctx.SendFile(path)
}

// Download sends a file as download.
func (r *Response) Download(path string, filename ...string) error {
	r.sent = true
	if len(filename) > 0 {
		return r.ctx.Download(path, filename[0])
	}
	return r.ctx.Download(path)
}

// Redirect redirects to another URL.
func (r *Response) Redirect(url string, status ...int) error {
	r.sent = true
	code := fiber.StatusFound
	if len(status) > 0 {
		code = status[0]
	}
	return r.ctx.Redirect().Status(code).To(url)
}

// RedirectBack redirects to the previous page, as reported by the Referer
// header, falling back to the supplied path or "/".
//
// The Referer is attacker-controlled, so it is only honoured when it points at
// this same host. Redirecting to it unconditionally would turn any handler
// calling this into an open redirect: an attacker sends the victim to a
// legitimate URL on this site carrying Referer: https://evil.example, and the
// application bounces them onward, lending its own domain's credibility to the
// destination.
func (r *Response) RedirectBack(fallback ...string) error {
	r.sent = true

	target := "/"
	if len(fallback) > 0 && fallback[0] != "" {
		target = fallback[0]
	}

	if referer := r.ctx.Get("Referer"); sameHostRedirect(referer, r.ctx.Host()) {
		target = referer
	}

	return r.ctx.Redirect().Status(fiber.StatusFound).To(target)
}

// sameHostRedirect reports whether target is a safe same-host redirect
// destination.
func sameHostRedirect(target, host string) bool {
	if target == "" {
		return false
	}

	// Reject protocol-relative forms up front. "//evil.example" inherits the
	// current scheme and leaves the origin, and browsers normalise a leading
	// backslash to a slash, so "/\evil.example" and "\\evil.example" are the
	// same attack written to slip past a naive check.
	if strings.HasPrefix(target, "//") ||
		strings.HasPrefix(target, `\\`) ||
		strings.HasPrefix(target, `/\`) ||
		strings.HasPrefix(target, `\/`) {
		return false
	}

	parsed, err := url.Parse(target)
	if err != nil {
		return false
	}

	// A relative reference ("/dashboard") carries neither scheme nor host and
	// therefore cannot leave the origin.
	if parsed.Scheme == "" && parsed.Host == "" {
		return true
	}

	// Anything else must be an absolute http(s) URL on this exact host. The
	// scheme check must come before the host comparison: opaque schemes such
	// as javascript: and data: parse with an empty Host and would otherwise
	// be mistaken for a harmless relative reference.
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return false
	}

	return strings.EqualFold(parsed.Host, host)
}

// RedirectRoute redirects to a named route, substituting params into the
// route's placeholders.
//
// The name is resolved against the router that dispatched the request -
// the same table ctx.RedirectToRoute(name, params) reads. An unknown name,
// or a parameter the route needs and params lacks, is an error rather
// than a redirect: sending the browser to a path made out of the name, or
// to the route's pattern, produces a 404 the caller cannot tell from a
// real one.
//
// Prefer ctx.RedirectToRoute where a Context is at hand: it returns a
// Redirector, which can also flash input and errors for the next request.
func (r *Response) RedirectRoute(name string, params ...map[string]any) error {
	router := routerFromCtx(r.ctx)
	if router == nil {
		return fmt.Errorf("redirect: no router available to resolve route %q", name)
	}

	// URLFor, not URL: a parameter left out is an error too, rather than
	// a redirect to the route's literal pattern - /posts/:post.
	target, err := router.URLFor(name, params...)
	if err != nil {
		return fmt.Errorf("redirect: %w", err)
	}

	r.sent = true
	return r.ctx.Redirect().Status(fiber.StatusFound).To(target)
}

// NoContent sends a 204 No Content response.
func (r *Response) NoContent() error {
	r.sent = true
	return r.ctx.SendStatus(fiber.StatusNoContent)
}

// Stream streams a response.
func (r *Response) Stream(contentType string, reader io.Reader) error {
	r.sent = true
	r.ctx.Set("Content-Type", contentType)
	return r.ctx.SendStream(reader)
}

// Write writes bytes to the response.
func (r *Response) Write(p []byte) (int, error) {
	r.sent = true
	return r.ctx.Write(p)
}

// Flush flushes the response.
// Note: Fiber handles this automatically in most cases.
func (r *Response) Flush() error {
	return nil
}

// Sent returns true if the response has been sent.
func (r *Response) Sent() bool {
	return r.sent
}

// Type sets the Content-Type header based on file extension or MIME type.
func (r *Response) Type(contentType string) *Response {
	r.ctx.Type(contentType)
	return r
}

// Vary adds a Vary header.
func (r *Response) Vary(headers ...string) *Response {
	for _, h := range headers {
		r.ctx.Vary(h)
	}
	return r
}

// Append appends a value to a header.
func (r *Response) Append(key, value string) *Response {
	r.ctx.Append(key, value)
	return r
}

// Cookie represents an HTTP cookie.
//
// It is an alias, not a copy: the builder below and Response.Cookie have to
// agree on one type, or a cookie built here could not be handed to the
// setter without a field-by-field copy written by the caller. The builder
// methods (WithPath, WithDomain, WithMaxAge, WithSecure, WithHTTPOnly,
// WithSameSite) live on contracts.Cookie.
type Cookie = contracts.Cookie

// NewCookie creates a new Cookie with defaults: rooted at "/", HTTPOnly so
// scripts cannot read it, and SameSite=Lax.
func NewCookie(name, value string) *contracts.Cookie {
	return &contracts.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/",
		HTTPOnly: true,
		SameSite: "Lax",
	}
}
