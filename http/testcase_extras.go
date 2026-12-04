package http

import (
	nethttp "net/http"
	"net/url"
	"strings"
)

// ActingAs authenticates every subsequent request as the given user,
// Laravel's actingAs: a guarded route can be exercised without driving
// the real login flow.
//
// It authenticates through the guards, not around them: the session
// guard, the token guards and the personal access token guard all report
// the user, so auth middleware lets the request in, and ctx.User() is the
// user in a handler. A personal access token guard sees a token with every
// ability; ActingAsToken narrows them.
//
// Only this test case's requests are authenticated: another test case on
// the same kernel is unaffected, and no request from outside a test can
// claim the user.
func (tc *TestCase) ActingAs(user any) *TestCase {
	tc.installUserInjector()
	tc.user = user
	tc.abilities = nil
	return tc
}

// ActingAsToken is ActingAs with a personal access token carrying exactly
// the given abilities, Sanctum::actingAs($user, $abilities): a route behind
// auth.RequireAbility answers 403 unless they cover it.
func (tc *TestCase) ActingAsToken(user any, abilities ...string) *TestCase {
	tc.ActingAs(user)
	tc.abilities = append([]string{}, abilities...)
	return tc
}

// ActingAsGuest drops the authenticated user, so one test case can cover
// both sides of an authorization boundary.
func (tc *TestCase) ActingAsGuest() *TestCase {
	tc.user = nil
	tc.abilities = nil
	return tc
}

// installUserInjector registers this test case with the kernel, once.
//
// The kernel marks the requests carrying its nonce before anything else
// runs, and the guards read that mark. The kernel's first router
// middleware - installed once per kernel - also puts the user on the
// context, for a handler that reads ctx.User() with no auth middleware in
// front of it.
func (tc *TestCase) installUserInjector() {
	if tc.injected {
		return
	}
	tc.injected = true
	tc.actor = tc.kernel.actors.register(tc)

	if tc.kernel.actors.injectorInstalled.Swap(true) {
		return
	}
	router := tc.kernel.router
	router.middleware = append([]MiddlewareFunc{func(ctx *Context, next func() error) error {
		if user, _, ok := ActingUser(ctx); ok {
			ctx.SetUser(user)
		}
		return next()
	}}, router.middleware...)
	router.middlewareChanged()
}

// WithCSRF makes the test case submit forms the way a browser does on a
// CSRF-protected site: a form sent with a POST, PUT, PATCH or DELETE
// carries the token the CSRF cookie holds in fieldName, unless the test
// put one there itself, and the Referer of the page fetched last.
//
// The token is minted by a page, so fetch the page holding the form first,
// as a reader would. testutil/apptest's Browser sets this up with the
// framework's cookie and field names.
func (tc *TestCase) WithCSRF(cookieName, fieldName string) *TestCase {
	tc.csrfCookie, tc.csrfField = cookieName, fieldName
	return tc
}

// WithoutCSRF stops WithCSRF's token being added, so a test can check
// that a form without one is refused.
func (tc *TestCase) WithoutCSRF() *TestCase {
	tc.csrfCookie, tc.csrfField = "", ""
	return tc
}

// testOrigin is the origin the in-process transport addresses a request
// to, and so the origin a browser on the page would report.
const testOrigin = "http://example.com"

// prepareBrowserRequest adds what a browser's form submission carries,
// when WithCSRF asked for it.
func (tc *TestCase) prepareBrowserRequest(request *TestRequest) {
	if tc.csrfField == "" {
		return
	}
	switch request.method {
	case "POST", "PUT", "PATCH", "DELETE":
	default:
		return
	}

	if _, set := request.headers["Referer"]; !set && tc.page != "" {
		request.headers["Referer"] = testOrigin + tc.page
	}

	token := tc.cookies[tc.csrfCookie]
	if token == "" || !strings.HasPrefix(request.headers["Content-Type"], "application/x-www-form-urlencoded") {
		return
	}
	values, err := url.ParseQuery(string(request.body))
	if err != nil || values.Has(tc.csrfField) {
		return
	}
	values.Set(tc.csrfField, token)
	request.body = []byte(values.Encode())
}

// rememberCookies stores the cookies a response set, so the next request
// carries them the way a browser would - which is what makes a session
// survive a redirect in a test.
func (tc *TestCase) rememberCookies(response *nethttp.Response) {
	if response == nil {
		return
	}
	if tc.cookies == nil {
		tc.cookies = make(map[string]string)
	}
	for _, cookie := range response.Cookies() {
		if cookie.MaxAge < 0 || cookie.Value == "" {
			delete(tc.cookies, cookie.Name)
			continue
		}
		tc.cookies[cookie.Name] = cookie.Value
	}
}

// FlushCookies empties the cookie jar, isolating what follows from what
// came before.
func (tc *TestCase) FlushCookies() *TestCase {
	tc.cookies = nil
	return tc
}

// Cookie returns a cookie the jar holds.
func (tc *TestCase) Cookie(name string) string {
	return tc.cookies[name]
}

// AssertJsonMissing fails when the path is present in the JSON body,
// which is how a response is checked for a field that must not leak.
func (r *TestResponse) AssertJsonMissing(path string) *TestResponse {
	if r.t == nil {
		return r
	}
	r.t.Helper()

	if _, err := r.jsonPath(path); err == nil {
		return r.fail("expected JSON path %q to be absent, it is present", path)
	}
	return r
}

// AssertHeaderMissing fails when the header is present.
func (r *TestResponse) AssertHeaderMissing(key string) *TestResponse {
	if r.t == nil {
		return r
	}
	r.t.Helper()

	if value := r.Header(key); value != "" {
		return r.fail("expected no %s header, got %q", key, value)
	}
	return r
}

// AssertCookie fails unless the response set a cookie with the value.
func (r *TestResponse) AssertCookie(name, expected string) *TestResponse {
	if r.t == nil {
		return r
	}
	r.t.Helper()

	for _, cookie := range r.resp.Cookies() {
		if cookie.Name != name {
			continue
		}
		if cookie.Value != expected {
			return r.fail("expected cookie %s to be %q, got %q", name, expected, cookie.Value)
		}
		return r
	}
	return r.fail("expected the response to set the cookie %s", name)
}

// AssertLocationContains fails unless the Location header contains the
// fragment, for redirects whose target carries a generated id.
func (r *TestResponse) AssertLocationContains(fragment string) *TestResponse {
	if r.t == nil {
		return r
	}
	r.t.Helper()

	location := r.Header("Location")
	if !strings.Contains(location, fragment) {
		return r.fail("expected the redirect target to contain %q, got %q", fragment, location)
	}
	return r
}
