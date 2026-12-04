package events

import (
	"reflect"
)

// TestingT is the subset of *testing.T the assertion helpers need.
type TestingT interface {
	Helper()
	Errorf(format string, args ...any)
}

// Fake switches the dispatcher into recording mode - Laravel's
// Event::fake. Dispatched events are captured instead of invoking
// listeners, and the assertion helpers inspect what fired:
//
//	dispatcher.Fake()
//	...
//	dispatcher.AssertDispatched(t, "user.registered")
func (d *Dispatcher) Fake() *Dispatcher {
	d.fakeMu.Lock()
	defer d.fakeMu.Unlock()
	d.faked = true
	d.recorded = nil
	return d
}

// Unfake returns the dispatcher to normal delivery.
func (d *Dispatcher) Unfake() {
	d.fakeMu.Lock()
	defer d.fakeMu.Unlock()
	d.faked = false
}

// isFaked reports whether dispatches are being recorded, and records
// the event when so.
func (d *Dispatcher) recordIfFaked(event Event) bool {
	d.fakeMu.Lock()
	defer d.fakeMu.Unlock()
	if !d.faked {
		return false
	}
	d.recorded = append(d.recorded, event)
	return true
}

// Recorded returns the events captured while faked.
func (d *Dispatcher) Recorded() []Event {
	d.fakeMu.Lock()
	defer d.fakeMu.Unlock()
	return append([]Event(nil), d.recorded...)
}

// AssertDispatched asserts an event with the given name was dispatched
// while faked.
func (d *Dispatcher) AssertDispatched(t TestingT, name string) {
	t.Helper()
	for _, event := range d.Recorded() {
		if event.Name() == name {
			return
		}
	}
	t.Errorf("expected event %q to have been dispatched", name)
}

// AssertNotDispatched asserts no event with the given name fired.
func (d *Dispatcher) AssertNotDispatched(t TestingT, name string) {
	t.Helper()
	for _, event := range d.Recorded() {
		if event.Name() == name {
			t.Errorf("expected event %q not to have been dispatched", name)
			return
		}
	}
}

// AssertDispatchedCount asserts how many events with the name fired.
func (d *Dispatcher) AssertDispatchedCount(t TestingT, name string, expected int) {
	t.Helper()
	count := 0
	for _, event := range d.Recorded() {
		if event.Name() == name {
			count++
		}
	}
	if count != expected {
		t.Errorf("expected event %q to have been dispatched %d times, got %d", name, expected, count)
	}
}

// AssertNothingDispatched asserts no events fired at all.
func (d *Dispatcher) AssertNothingDispatched(t TestingT) {
	t.Helper()
	if recorded := d.Recorded(); len(recorded) > 0 {
		t.Errorf("expected no events, got %d (first: %s)", len(recorded), recorded[0].Name())
	}
}

// DispatchedOfType returns recorded events of type T - an Event
// dispatched directly, or any struct sent with Emit. T may be the pointer
// or the struct: *UserRegistered and UserRegistered both find an
// emitted &UserRegistered{}.
func DispatchedOfType[T any](d *Dispatcher) []T {
	var matches []T
	for _, event := range d.Recorded() {
		if typed, ok := as[T](Payload(event)); ok {
			matches = append(matches, typed)
		}
	}
	return matches
}

// as converts a recorded event to T, across a pointer either way.
func as[T any](value any) (T, bool) {
	if typed, ok := value.(T); ok {
		return typed, true
	}
	var zero T
	v := reflect.ValueOf(value)
	if !v.IsValid() {
		return zero, false
	}
	want := reflect.TypeFor[T]()
	switch {
	case v.Kind() == reflect.Pointer && !v.IsNil() && v.Elem().Type() == want:
		return v.Elem().Interface().(T), true
	case want.Kind() == reflect.Pointer && v.Type() == want.Elem():
		pointer := reflect.New(v.Type())
		pointer.Elem().Set(v)
		return pointer.Interface().(T), true
	}
	return zero, false
}

// typeLabel names T in an assertion's failure.
func typeLabel[T any]() string {
	return reflect.TypeFor[T]().String()
}

// matching returns the recorded events of type T the predicate accepts.
func matching[T any](d *Dispatcher, match []func(T) bool) []T {
	var found []T
	for _, event := range DispatchedOfType[T](d) {
		if len(match) == 0 || match[0](event) {
			found = append(found, event)
		}
	}
	return found
}

// AssertDispatchedEvent asserts an event of type T fired, optionally
// matching a predicate. T need not implement Event: a struct sent with
// Emit is found by its type too.
//
// Prefer it to AssertDispatched(t, "name"): a misspelt type does not
// compile, where a misspelt name only fails to match.
func AssertDispatchedEvent[T any](t TestingT, d *Dispatcher, match ...func(T) bool) {
	t.Helper()
	if len(matching(d, match)) > 0 {
		return
	}
	t.Errorf("expected an event of type %s to have been dispatched", typeLabel[T]())
}

// AssertNotDispatchedEvent asserts no event of type T fired - none the
// predicate accepts, when one is given. Unlike AssertNotDispatched(t,
// "monitor_recoverd"), which a typo makes pass, the type is checked by
// the compiler.
func AssertNotDispatchedEvent[T any](t TestingT, d *Dispatcher, match ...func(T) bool) {
	t.Helper()
	if found := matching(d, match); len(found) > 0 {
		t.Errorf("expected no event of type %s to have been dispatched, got %d", typeLabel[T](), len(found))
	}
}

// AssertDispatchedEventCount asserts how many events of type T fired.
func AssertDispatchedEventCount[T any](t TestingT, d *Dispatcher, expected int) {
	t.Helper()
	if count := len(DispatchedOfType[T](d)); count != expected {
		t.Errorf("expected an event of type %s to have been dispatched %d times, got %d", typeLabel[T](), expected, count)
	}
}
