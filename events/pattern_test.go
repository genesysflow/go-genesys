package events_test

import (
	"testing"

	"github.com/genesysflow/go-genesys/events"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type named string

func (n named) Name() string { return string(n) }

// Listen with a "*" in the name receives every event whose name matches,
// as Laravel's wildcard listeners do - not only an event literally named
// "monitor_*".
func TestPatternListeners(t *testing.T) {
	d := events.NewDispatcher()
	var got []string
	record := func(label string) events.Listener {
		return func(event events.Event) error {
			got = append(got, label+":"+event.Name())
			return nil
		}
	}
	d.Listen("monitor_*", record("underscore"))
	d.Listen("monitor.*", record("dot"))
	d.Listen("*.failed", record("suffix"))
	d.Listen("job.*.done", record("middle"))
	d.Listen("monitor_down", record("exact"))
	d.ListenAll(record("all"))

	for _, name := range []string{"monitor_down", "monitor.up.slow", "payment.failed", "job.import.done", "job.done", "monitor"} {
		require.NoError(t, d.Dispatch(named(name)))
	}

	assert.Equal(t, []string{
		// An event's own listeners first, then patterns, then ListenAll.
		"exact:monitor_down", "underscore:monitor_down", "all:monitor_down",
		"dot:monitor.up.slow", "all:monitor.up.slow",
		"suffix:payment.failed", "all:payment.failed",
		"middle:job.import.done", "all:job.import.done",
		"all:job.done",
		"all:monitor",
	}, got)
}

func TestPatternListenersInTheListenerQueries(t *testing.T) {
	d := events.NewDispatcher()
	d.Listen("monitor.*", func(events.Event) error { return nil })
	d.Listen("monitor.*", func(events.Event) error { return nil })

	assert.True(t, d.HasListeners("monitor.down"), "a matching pattern is a listener")
	assert.True(t, d.HasListeners("monitor.*"))
	assert.False(t, d.HasListeners("billing.down"))
	assert.Equal(t, 2, d.ListenerCounts()["monitor.*"])

	d.Forget("monitor.*")
	assert.False(t, d.HasListeners("monitor.down"))
	called := false
	d.Listen("other", func(events.Event) error { called = true; return nil })
	require.NoError(t, d.Dispatch(named("monitor.down")))
	assert.False(t, called)
}

// A plain struct is an event (events.md says so), so the typed
// assertions take one, and find it by pointer or by value.
type monitorRecovered struct{ Monitor string }
type monitorDown struct{ Monitor string }

func TestTypedAssertionsTakeAnyStruct(t *testing.T) {
	d := events.NewDispatcher().Fake()
	require.NoError(t, events.Emit(d, &monitorRecovered{Monitor: "api"}))

	events.AssertDispatchedEvent[*monitorRecovered](t, d)
	events.AssertDispatchedEvent[monitorRecovered](t, d, func(e monitorRecovered) bool { return e.Monitor == "api" })
	events.AssertDispatchedEventCount[*monitorRecovered](t, d, 1)
	events.AssertNotDispatchedEvent[*monitorDown](t, d)
	events.AssertNotDispatchedEvent[monitorDown](t, d)

	recorder := &recordingT{}
	events.AssertNotDispatchedEvent[monitorRecovered](recorder, d)
	events.AssertNotDispatchedEvent[*monitorRecovered](recorder, d)
	events.AssertDispatchedEvent[*monitorDown](recorder, d)
	events.AssertDispatchedEventCount[monitorRecovered](recorder, d, 2)
	assert.Len(t, recorder.errors, 4, "each wrong assertion fails, pointer or value")
}

// Payload hands a name or pattern listener the struct Emit sent.
func TestPayloadUnwrapsAnEmittedStruct(t *testing.T) {
	d := events.NewDispatcher()
	var got *monitorDown
	d.Listen("*monitorDown", func(event events.Event) error {
		got, _ = events.Payload(event).(*monitorDown)
		return nil
	})
	require.NoError(t, events.Emit(d, &monitorDown{Monitor: "db"}))
	require.NotNil(t, got)
	assert.Equal(t, "db", got.Monitor)

	direct := named("x")
	assert.Equal(t, events.Event(direct), events.Payload(direct))
}

type recordingT struct{ errors []string }

func (r *recordingT) Helper() {}
func (r *recordingT) Errorf(format string, args ...any) {
	r.errors = append(r.errors, format)
}

type box[T any] struct{ Value T }

// A generic event type's name has a "*" in it (box[*monitorDown]); the
// typed Listen registers it exactly, not as a pattern.
func TestTypedListenOnAGenericTypeIsExact(t *testing.T) {
	d := events.NewDispatcher()
	got := 0
	events.Listen(d, func(e *box[*monitorDown]) error { got++; return nil })
	require.NoError(t, events.Emit(d, &box[*monitorDown]{}))
	require.NoError(t, events.Emit(d, &box[int]{}))
	require.NoError(t, events.Emit(d, &box[**monitorDown]{})) // a pattern "box[*…monitorDown]" would match this
	assert.Equal(t, 1, got)
}
