package client

import (
	"context"
	"fmt"
	"io"
	nethttp "net/http"
	"strings"
	"sync"
	"sync/atomic"
)

// Fake stubs HTTP responses and records requests - Laravel's
// Http::fake(). Attach it to a request builder and every send is
// answered from the stubs instead of the network:
//
//	fake := client.NewFake().
//	    Respond("https://api.example.com/users*", 200, `[{"id":1}]`).
//	    Respond("*", 404, "")
//
//	resp, _ := client.New().WithFake(fake).Get("https://api.example.com/users")
//	fake.AssertSent(t, "GET", "https://api.example.com/users*")
type Fake struct {
	mu       sync.Mutex
	stubs    []fakeStub
	recorded []RecordedRequest
}

type fakeStub struct {
	pattern string
	status  int
	body    string
	headers map[string]string
}

// RecordedRequest is one request the fake intercepted.
type RecordedRequest struct {
	Method string
	URL    string
	Header nethttp.Header
	Body   string
}

// NewFake creates an empty fake; unmatched requests get 200 "".
func NewFake() *Fake {
	return &Fake{}
}

// Respond stubs responses for URLs matching pattern. Patterns match
// exactly, or by prefix with a trailing "*"; "*" alone matches
// everything. Stubs are consulted in registration order.
func (f *Fake) Respond(pattern string, status int, body string, headers ...map[string]string) *Fake {
	stub := fakeStub{pattern: pattern, status: status, body: body}
	if len(headers) > 0 {
		stub.headers = headers[0]
	}
	f.mu.Lock()
	f.stubs = append(f.stubs, stub)
	f.mu.Unlock()
	return f
}

func matchesPattern(pattern, url string) bool {
	if pattern == "*" {
		return true
	}
	if prefix, ok := strings.CutSuffix(pattern, "*"); ok {
		return strings.HasPrefix(url, prefix)
	}
	return pattern == url
}

// RoundTrip implements http.RoundTripper: record, match, answer.
func (f *Fake) RoundTrip(req *nethttp.Request) (*nethttp.Response, error) {
	body := ""
	if req.Body != nil {
		raw, _ := io.ReadAll(req.Body)
		req.Body.Close()
		body = string(raw)
	}

	f.mu.Lock()
	f.recorded = append(f.recorded, RecordedRequest{
		Method: req.Method,
		URL:    req.URL.String(),
		Header: req.Header.Clone(),
		Body:   body,
	})
	stubs := append([]fakeStub(nil), f.stubs...)
	f.mu.Unlock()

	status, respBody := 200, ""
	var headers map[string]string
	for _, stub := range stubs {
		if matchesPattern(stub.pattern, req.URL.String()) {
			status, respBody, headers = stub.status, stub.body, stub.headers
			break
		}
	}

	resp := &nethttp.Response{
		StatusCode: status,
		Status:     fmt.Sprintf("%d %s", status, nethttp.StatusText(status)),
		Body:       io.NopCloser(strings.NewReader(respBody)),
		Header:     nethttp.Header{},
		Request:    req,
	}
	for k, v := range headers {
		resp.Header.Set(k, v)
	}
	return resp, nil
}

// Requests returns everything sent through the fake, in order.
func (f *Fake) Requests() []RecordedRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]RecordedRequest(nil), f.recorded...)
}

// testingT is the minimal testing surface the assertions need.
type testingT interface {
	Helper()
	Errorf(format string, args ...any)
}

// AssertSent fails the test unless a request matching method and URL
// pattern was sent.
func (f *Fake) AssertSent(t testingT, method, pattern string) {
	t.Helper()
	for _, r := range f.Requests() {
		if strings.EqualFold(r.Method, method) && matchesPattern(pattern, r.URL) {
			return
		}
	}
	t.Errorf("client: expected a %s request matching %q; got %d request(s)", method, pattern, len(f.Requests()))
}

// AssertNotSent fails the test when a matching request was sent.
func (f *Fake) AssertNotSent(t testingT, method, pattern string) {
	t.Helper()
	for _, r := range f.Requests() {
		if strings.EqualFold(r.Method, method) && matchesPattern(pattern, r.URL) {
			t.Errorf("client: unexpected %s request to %s", r.Method, r.URL)
			return
		}
	}
}

// AssertNothingSent fails the test when any request was sent.
func (f *Fake) AssertNothingSent(t testingT) {
	t.Helper()
	if n := len(f.Requests()); n > 0 {
		t.Errorf("client: expected no requests, got %d", n)
	}
}

// WithFake routes this builder's requests through the fake instead of
// the network.
func (r *Request) WithFake(fake *Fake) *Request {
	r.client.Transport = fake
	return r
}

// --- fakes beyond one request ----------------------------------------

// TB is the part of testing.TB the fakes need.
type TB interface {
	Helper()
	Cleanup(func())
	Fatalf(format string, args ...any)
}

// global is the fake answering every request that has none of its own,
// while a test has one installed (see FakeAll).
var global atomic.Pointer[Fake]

// FakeAll answers every request the process sends - from client.New(),
// client.Get, client.Post, anywhere - until the test ends, Laravel's
// Http::fake(), and returns it to stub and assert with:
//
//	fake := client.FakeAll(t).Respond("https://api.example.com/*", 200, `{"ok":true}`)
//	// ... the code under test calls client.New().Get(...) ...
//	fake.AssertSent(t, "GET", "https://api.example.com/rates*")
//
// A request with its own fake (WithFake), or whose context carries one
// (FakeContext), uses that instead.
//
// The fake is process-wide, so only one test may hold it at a time: a
// second test calling FakeAll while one is installed fails at once rather
// than have the two answer each other's requests. Tests that run in
// parallel fake per context with FakeContext.
func FakeAll(t TB) *Fake {
	t.Helper()
	fake := NewFake()
	if !global.CompareAndSwap(nil, fake) {
		t.Fatalf("client.FakeAll: another test's fake is installed; tests that run in parallel fake per request context with client.FakeContext")
		return fake
	}
	t.Cleanup(func() { global.CompareAndSwap(fake, nil) })
	return fake
}

// fakeContextKey carries a fake in a context.
type fakeContextKey struct{}

// FakeContext returns a context whose requests the fake answers: every
// request sent with WithContext(ctx), or a context derived from it. It
// is how tests that run in parallel fake without seeing each other's
// requests - the code under test sends with the context the test gives
// it, a request's ctx.Context() included:
//
//	fake := client.NewFake().Respond("*", 200, `{"rate":1.1}`)
//	ctx := client.FakeContext(context.Background(), fake)
//	rate, err := rates.Fetch(ctx) // client.New().WithContext(ctx).Get(...)
func FakeContext(ctx context.Context, fake *Fake) context.Context {
	return context.WithValue(ctx, fakeContextKey{}, fake)
}

// fakeFor returns the fake that answers a request sent under ctx without
// one of its own: the context's, else the process-wide one (FakeAll).
func fakeFor(ctx context.Context) *Fake {
	if ctx != nil {
		if fake, ok := ctx.Value(fakeContextKey{}).(*Fake); ok && fake != nil {
			return fake
		}
	}
	return global.Load()
}
