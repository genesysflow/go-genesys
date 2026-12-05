# HTTP Client

A fluent client for outbound requests, mirroring Laravel's `Http` facade.

```go
import "github.com/genesysflow/go-genesys/client"

resp, err := client.New().
    BaseURL("https://api.example.com").
    WithToken(apiToken).
    WithHeader("X-Request-Id", requestID).
    WithQuery("page", "2").
    Timeout(10 * time.Second).
    Retry(3, time.Second).
    Get("/users")

if err != nil {
    return err // network failure after all retries
}
if resp.Failed() {
    return fmt.Errorf("api returned %d: %s", resp.Status(), resp.String())
}

var users []User
if err := resp.JSON(&users); err != nil {
    return err
}
```

## Sending bodies

```go
// JSON (default for maps/structs)
resp, err := client.New().Post(url, map[string]string{"name": "Ada"})

// Form-encoded
resp, err = client.New().AsForm().Post(url, map[string]string{"name": "Ada"})

// Raw
resp, err = client.New().WithHeader("Content-Type", "text/plain").Post(url, "raw body")
```

## Retries

`Retry(times, delay)` retries network errors and 5xx responses; 4xx
responses are returned immediately (client errors will not succeed on
retry).

When the last attempt still answers 5xx, that response is returned with
`err == nil`, as Laravel's retry returns the last response: the request
completed, and its status says how. Check `resp.Failed()` (or
`resp.ServerError()`) as well as `err`. Only a request that never got a
response - a network error on every attempt, or a cancelled context - is
an error.

## Context

`WithContext` ties the request to a context: it stops when the context
is cancelled, including while waiting between retries. With tracing on,
each attempt is a span and the request carries `traceparent` to the
service it calls:

```go
resp, err := client.New().WithContext(ctx.Context()).Get("https://api.example.com/rates")
```

## Response helpers

```go
resp.Status()        // int
resp.Body()          // []byte
resp.String()        // string
resp.JSON(&target)   // unmarshal
resp.Header("ETag")
resp.Successful()    // 2xx
resp.ClientError()   // 4xx
resp.ServerError()   // 5xx
```

Shorthands `client.Get(url)` and `client.Post(url, body)` use default
settings.

## Testing

A `client.Fake` stubs responses by URL pattern and records the requests.
Patterns match exactly, or by prefix with a trailing `*`; `"*"` matches
everything; unmatched requests get `200` with an empty body.

### Faking every request

`client.FakeAll(t)` answers every request the process sends until the
test ends - Laravel's `Http::fake()` - wherever the code under test
builds its request:

```go
func TestRatesAreCached(t *testing.T) {
    fake := client.FakeAll(t).
        Respond("https://api.example.com/rates*", 200, `{"EUR":1.1}`).
        Respond("*", 404, "")

    // ... the code under test calls client.New().Get(...) or client.Get(...) ...

    fake.AssertSent(t, "GET", "https://api.example.com/rates*")
    fake.AssertNotSent(t, "POST", "*")
}
```

It is process-wide, so only one test holds it at a time: a second test
calling `FakeAll` while one is installed fails at once, rather than the
two answering each other's requests. Tests that call `t.Parallel()` fake
per context instead.

### Faking per context

`client.FakeContext(ctx, fake)` returns a context whose requests the fake
answers - every request sent with `WithContext` of it, or of a context
derived from it - so parallel tests never see each other's stubs:

```go
func TestFetchRate(t *testing.T) {
    t.Parallel()
    fake := client.NewFake().Respond("*", 200, `{"EUR":1.1}`)
    ctx := client.FakeContext(context.Background(), fake)

    rate, err := rates.Fetch(ctx, "EUR") // client.New().WithContext(ctx).Get(...)
    ...
}
```

### Faking one request

`client.New().WithFake(fake)` routes a single builder's requests through
the fake. A request's own fake wins over its context's, which wins over
`FakeAll`'s.
