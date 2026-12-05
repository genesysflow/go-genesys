package client_test

import (
	"context"
	"fmt"
	nethttp "net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/genesysflow/go-genesys/client"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// FakeAll answers every request without a fake of its own - the
// package shorthands included - until the test ends.
func TestFakeAllAnswersEveryRequestUntilTheTestEnds(t *testing.T) {
	server := httptest.NewServer(nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		fmt.Fprint(w, "real")
	}))
	t.Cleanup(server.Close)

	t.Run("faked", func(t *testing.T) {
		fake := client.FakeAll(t).Respond(server.URL+"/*", 202, "faked")

		resp, err := client.Get(server.URL + "/a")
		require.NoError(t, err)
		assert.Equal(t, 202, resp.Status())
		assert.Equal(t, "faked", resp.String())

		resp, err = client.New().Post(server.URL+"/b", map[string]string{"x": "y"})
		require.NoError(t, err)
		assert.Equal(t, "faked", resp.String())

		// A request's own fake, and its context's, win over the global one.
		own := client.NewFake().Respond("*", 201, "own")
		resp, err = client.New().WithFake(own).Get(server.URL + "/c")
		require.NoError(t, err)
		assert.Equal(t, "own", resp.String())

		scoped := client.NewFake().Respond("*", 203, "scoped")
		resp, err = client.New().WithContext(client.FakeContext(context.Background(), scoped)).Get(server.URL + "/d")
		require.NoError(t, err)
		assert.Equal(t, "scoped", resp.String())

		fake.AssertSent(t, "GET", server.URL+"/a")
		fake.AssertSent(t, "POST", server.URL+"/b")
		fake.AssertNotSent(t, "GET", server.URL+"/c")
		assert.Len(t, fake.Requests(), 2)
	})

	resp, err := client.Get(server.URL)
	require.NoError(t, err)
	assert.Equal(t, "real", resp.String(), "the fake ended with the test that installed it")
}

// Only one test holds the process-wide fake: a second one fails at once
// rather than answer, or have answered, the other's requests.
func TestFakeAllRefusesASecondHolder(t *testing.T) {
	client.FakeAll(t)

	second := &fatalRecorder{}
	client.FakeAll(second)
	require.Len(t, second.fatals, 1)
	assert.Contains(t, second.fatals[0], "client.FakeContext")
	assert.Empty(t, second.cleanups, "the refused fake installs nothing to clean up")
}

// Parallel tests fake per context and never see each other's stubs or
// requests.
func TestFakeContextIsolatesParallelTests(t *testing.T) {
	for i := range 8 {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			t.Parallel()
			body := fmt.Sprintf("answer-%d", i)
			fake := client.NewFake().Respond("*", 200, body)
			ctx := client.FakeContext(context.Background(), fake)

			for range 20 {
				resp, err := client.New().WithContext(ctx).Get(fmt.Sprintf("https://api.example.test/%d", i))
				require.NoError(t, err)
				require.Equal(t, body, resp.String())
			}
			requests := fake.Requests()
			require.Len(t, requests, 20)
			for _, request := range requests {
				assert.Equal(t, fmt.Sprintf("https://api.example.test/%d", i), request.URL)
			}
		})
	}
}

// After its retries a 5xx response is returned with a nil error: the
// request completed, and its status says how.
func TestRetriedServerErrorIsAResponseNotAnError(t *testing.T) {
	fake := client.NewFake().Respond("*", 503, "down")
	resp, err := client.New().WithFake(fake).Retry(2, time.Millisecond).Get("https://api.example.test/")
	require.NoError(t, err)
	assert.Equal(t, 503, resp.Status())
	assert.True(t, resp.Failed())
	assert.Len(t, fake.Requests(), 3)
}

type fatalRecorder struct {
	fatals   []string
	cleanups []func()
}

func (r *fatalRecorder) Helper()           {}
func (r *fatalRecorder) Cleanup(fn func()) { r.cleanups = append(r.cleanups, fn) }
func (r *fatalRecorder) Fatalf(format string, args ...any) {
	r.fatals = append(r.fatals, fmt.Sprintf(format, args...))
}
