package http

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v3"
)

// TestingT is the subset of *testing.T the assertion helpers need.
type TestingT interface {
	Helper()
	Errorf(format string, args ...any)
}

// TestCase drives HTTP requests through a kernel with Laravel-style
// response assertions:
//
//	tc := http.NewTestCase(t, kernel)
//	tc.Get("/users").AssertOK().AssertJsonPath("data.0.name", "Ada")
type TestCase struct {
	t       TestingT
	kernel  *Kernel
	headers map[string]string

	// user is who every request is authenticated as, by ActingAs;
	// abilities are those of the token it acts with (nil: every ability).
	// actor is the nonce the kernel knows this test case by.
	user      any
	abilities []string
	actor     string
	injected  bool

	// cookies is the jar carried between requests, so a session survives
	// a redirect the way a browser's would.
	cookies map[string]string

	// csrfCookie and csrfField are set by WithCSRF: the cookie the token
	// arrives in, and the form field a submission echoes it in. page is
	// the last page fetched, the Referer a form posted from it carries.
	csrfCookie string
	csrfField  string
	page       string
}

// NewTestCase creates a test case bound to a kernel.
func NewTestCase(t TestingT, kernel *Kernel) *TestCase {
	return &TestCase{t: t, kernel: kernel, headers: make(map[string]string)}
}

// WithHeader sends a default header with every request.
func (tc *TestCase) WithHeader(key, value string) *TestCase {
	tc.headers[key] = value
	return tc
}

// WithToken sends a bearer token with every request.
func (tc *TestCase) WithToken(token string) *TestCase {
	return tc.WithHeader("Authorization", "Bearer "+token)
}

// Do executes a TestRequest against the kernel.
func (tc *TestCase) Do(request *TestRequest) *TestResponse {
	for key, value := range tc.headers {
		if _, set := request.headers[key]; !set {
			request.headers[key] = value
		}
	}
	for name, value := range tc.cookies {
		if !request.hasCookie(name) {
			request.WithCookie(name, value)
		}
	}
	tc.prepareBrowserRequest(request)

	outgoing := request.toHTTPRequest()
	// The acting user's nonce goes on this request only, never into the
	// reusable TestRequest, which another client could send as a guest.
	outgoing.Header.Del(testActorHeader)
	if tc.user != nil && tc.actor != "" {
		outgoing.Header.Set(testActorHeader, tc.actor)
	}
	resp, err := tc.kernel.Fiber().Test(outgoing, fiber.TestConfig{Timeout: 0})
	if err != nil {
		tc.t.Helper()
		tc.t.Errorf("http test: request %s %s failed: %v", request.method, request.path, err)
		return &TestResponse{t: tc.t}
	}

	tc.rememberCookies(resp)
	if request.method == "GET" && resp.StatusCode == 200 {
		tc.page = request.path
	}

	response := newTestResponse(resp)
	response.t = tc.t
	return response
}

// Get performs a GET request.
func (tc *TestCase) Get(path string) *TestResponse {
	return tc.Do(Get(path))
}

// Post performs a POST request with a JSON body.
func (tc *TestCase) Post(path string, body ...any) *TestResponse {
	request := Post(path)
	if len(body) > 0 {
		request.WithJSON(body[0])
	}
	return tc.Do(request)
}

// Put performs a PUT request with a JSON body.
func (tc *TestCase) Put(path string, body ...any) *TestResponse {
	request := Put(path)
	if len(body) > 0 {
		request.WithJSON(body[0])
	}
	return tc.Do(request)
}

// Patch performs a PATCH request with a JSON body.
func (tc *TestCase) Patch(path string, body ...any) *TestResponse {
	request := Patch(path)
	if len(body) > 0 {
		request.WithJSON(body[0])
	}
	return tc.Do(request)
}

// Delete performs a DELETE request.
func (tc *TestCase) Delete(path string) *TestResponse {
	return tc.Do(Delete(path))
}

// PostForm performs a POST request with a form body.
func (tc *TestCase) PostForm(path string, data map[string]string) *TestResponse {
	return tc.Do(Post(path).WithForm(data))
}

// --- assertions ---

func (r *TestResponse) fail(format string, args ...any) *TestResponse {
	if r.t != nil {
		r.t.Helper()
		r.t.Errorf(format, args...)
	}
	return r
}

// AssertStatus asserts the response status code.
func (r *TestResponse) AssertStatus(expected int) *TestResponse {
	if r.resp == nil {
		return r.fail("http test: no response (the request itself failed)")
	}
	if r.resp.StatusCode != expected {
		return r.fail("expected status %d, got %d\n%s", expected, r.resp.StatusCode, bodyExcerpt(r.body))
	}
	return r
}

// AssertOK asserts a 200 response.
func (r *TestResponse) AssertOK() *TestResponse { return r.AssertStatus(200) }

// AssertCreated asserts a 201 response.
func (r *TestResponse) AssertCreated() *TestResponse { return r.AssertStatus(201) }

// AssertNoContent asserts a 204 response.
func (r *TestResponse) AssertNoContent() *TestResponse { return r.AssertStatus(204) }

// AssertBadRequest asserts a 400 response.
func (r *TestResponse) AssertBadRequest() *TestResponse { return r.AssertStatus(400) }

// AssertUnauthorized asserts a 401 response.
func (r *TestResponse) AssertUnauthorized() *TestResponse { return r.AssertStatus(401) }

// AssertForbidden asserts a 403 response.
func (r *TestResponse) AssertForbidden() *TestResponse { return r.AssertStatus(403) }

// AssertNotFound asserts a 404 response.
func (r *TestResponse) AssertNotFound() *TestResponse { return r.AssertStatus(404) }

// AssertUnprocessable asserts a 422 response.
func (r *TestResponse) AssertUnprocessable() *TestResponse { return r.AssertStatus(422) }

// AssertRedirect asserts a redirect, optionally to a specific location.
func (r *TestResponse) AssertRedirect(location ...string) *TestResponse {
	if r.resp == nil {
		return r.fail("http test: no response")
	}
	if r.resp.StatusCode < 300 || r.resp.StatusCode > 399 {
		return r.fail("expected a redirect, got status %d", r.resp.StatusCode)
	}
	if len(location) > 0 {
		if got := r.resp.Header.Get("Location"); got != location[0] {
			return r.fail("expected redirect to %q, got %q", location[0], got)
		}
	}
	return r
}

// AssertHeader asserts a response header value.
func (r *TestResponse) AssertHeader(key, expected string) *TestResponse {
	if got := r.Header(key); got != expected {
		return r.fail("expected header %s=%q, got %q", key, expected, got)
	}
	return r
}

// AssertSee asserts the body contains the given text.
func (r *TestResponse) AssertSee(text string) *TestResponse {
	if !strings.Contains(string(r.body), text) {
		return r.fail("expected body to contain %q\n%s", text, bodyExcerpt(r.body))
	}
	return r
}

// AssertDontSee asserts the body does not contain the given text.
func (r *TestResponse) AssertDontSee(text string) *TestResponse {
	if strings.Contains(string(r.body), text) {
		return r.fail("expected body not to contain %q\n%s", text, bodyExcerpt(r.body))
	}
	return r
}

// AssertJson asserts that every key/value pair appears at the top level
// of the JSON response (extra keys are allowed).
func (r *TestResponse) AssertJson(subset map[string]any) *TestResponse {
	var decoded map[string]any
	if err := json.Unmarshal(r.body, &decoded); err != nil {
		return r.fail("response is not JSON: %v\n%s", err, bodyExcerpt(r.body))
	}
	for key, expected := range subset {
		got, exists := decoded[key]
		if !exists {
			r.fail("expected JSON key %q\n%s", key, bodyExcerpt(r.body))
			continue
		}
		if !jsonEqual(expected, got) {
			r.fail("expected JSON %q to be %v, got %v", key, expected, got)
		}
	}
	return r
}

// AssertJsonPath asserts a value at a dot-notation path, with numeric
// segments indexing arrays: "data.0.name".
func (r *TestResponse) AssertJsonPath(path string, expected any) *TestResponse {
	got, err := r.jsonPath(path)
	if err != nil {
		return r.fail("%v\n%s", err, bodyExcerpt(r.body))
	}
	if !jsonEqual(expected, got) {
		return r.fail("expected JSON path %q to be %v, got %v", path, expected, got)
	}
	return r
}

// AssertJsonCount asserts the length of the array at a path ("" for the
// response root).
func (r *TestResponse) AssertJsonCount(path string, expected int) *TestResponse {
	got, err := r.jsonPath(path)
	if err != nil {
		return r.fail("%v", err)
	}
	list, ok := got.([]any)
	if !ok {
		return r.fail("expected JSON path %q to be an array, got %T", path, got)
	}
	if len(list) != expected {
		return r.fail("expected %d items at %q, got %d", expected, path, len(list))
	}
	return r
}

// AssertValidationError asserts the Laravel-shaped 422 payload has an
// error for the given field.
func (r *TestResponse) AssertValidationError(field string) *TestResponse {
	r.AssertStatus(422)
	got, err := r.jsonPath("errors." + field)
	if err != nil || got == nil {
		return r.fail("expected a validation error for %q\n%s", field, bodyExcerpt(r.body))
	}
	return r
}

// jsonPath resolves a dot-notation path in the JSON body.
func (r *TestResponse) jsonPath(path string) (any, error) {
	var current any
	if err := json.Unmarshal(r.body, &current); err != nil {
		return nil, fmt.Errorf("response is not JSON: %w", err)
	}
	if path == "" {
		return current, nil
	}
	for _, segment := range strings.Split(path, ".") {
		switch node := current.(type) {
		case map[string]any:
			value, ok := node[segment]
			if !ok {
				return nil, fmt.Errorf("JSON path %q: key %q not found", path, segment)
			}
			current = value
		case []any:
			index, err := strconv.Atoi(segment)
			if err != nil || index < 0 || index >= len(node) {
				return nil, fmt.Errorf("JSON path %q: bad array index %q", path, segment)
			}
			current = node[index]
		default:
			return nil, fmt.Errorf("JSON path %q: cannot descend into %T at %q", path, current, segment)
		}
	}
	return current, nil
}

// jsonEqual compares an expected Go value with a decoded JSON value by
// normalizing both through JSON encoding.
func jsonEqual(expected, got any) bool {
	expectedJSON, err1 := json.Marshal(expected)
	gotJSON, err2 := json.Marshal(got)
	if err1 != nil || err2 != nil {
		return reflect.DeepEqual(expected, got)
	}
	var e, g any
	json.Unmarshal(expectedJSON, &e)
	json.Unmarshal(gotJSON, &g)
	return reflect.DeepEqual(e, g)
}

// excerptLimit caps how much of a body a failed assertion prints: enough
// for a whole page's content, not so much a JSON dump buries the failure.
const excerptLimit = 4096

// bodyExcerpt is the part of a response body worth showing when an
// assertion about it fails. A body that fits is shown whole. An HTML page
// that does not is narrowed to its <main>, or failing that its <body> -
// the head is stylesheets and meta tags, never what a test was looking
// for - and whatever is still too long is cut at the limit, saying so.
func bodyExcerpt(body []byte) string {
	text := string(body)
	label := "body"
	if len(text) > excerptLimit {
		for _, tag := range []string{"main", "body"} {
			if inner, ok := htmlElement(text, tag); ok {
				text, label = inner, "<"+tag+">"
				break
			}
		}
	}
	if len(text) > excerptLimit {
		return fmt.Sprintf("%s (first %d of %d bytes):\n%s\n...", label, excerptLimit, len(text), text[:excerptLimit])
	}
	return fmt.Sprintf("%s:\n%s", label, text)
}

// htmlElement returns the first <tag ...>...</tag> element in a page,
// tags included, matching the tag name case-insensitively. Only ASCII
// letters are folded, so offsets into the folded copy are offsets into
// the page.
func htmlElement(page, tag string) (string, bool) {
	lower := asciiLower(page)
	start := -1
	for from := 0; ; {
		i := strings.Index(lower[from:], "<"+tag)
		if i < 0 {
			return "", false
		}
		i += from
		if next := i + 1 + len(tag); next < len(lower) && (lower[next] == '>' || lower[next] == ' ' || lower[next] == '\t' || lower[next] == '\n' || lower[next] == '\r') {
			start = i
			break
		}
		from = i + 1
	}
	end := strings.LastIndex(lower, "</"+tag+">")
	if end < start {
		return "", false
	}
	return page[start : end+len("</"+tag+">")], true
}

// asciiLower lowercases s's ASCII letters only, keeping every byte where
// it was; strings.ToLower can change a string's length.
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}
