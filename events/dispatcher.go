package events

import (
	"strings"
	"sync"
)

// Listener is the function signature for event listeners.
type Listener func(event Event) error

// patternListener is a listener registered under a name with a "*" in
// it, which receives every event whose name the pattern matches.
type patternListener struct {
	pattern  string
	matches  func(name string) bool
	listener Listener
}

// Dispatcher manages event listeners and dispatching.
type Dispatcher struct {
	listeners map[string][]Listener
	patterns  []patternListener
	wildcards []Listener
	mu        sync.RWMutex

	// fake-mode state (see fake.go)
	fakeMu   sync.Mutex
	faked    bool
	recorded []Event
}

// NewDispatcher creates a new event dispatcher.
func NewDispatcher() *Dispatcher {
	return &Dispatcher{
		listeners: make(map[string][]Listener),
	}
}

// Listen registers a listener for an event by name. A "*" in the name
// makes it a pattern, as in Laravel: the listener receives every event
// whose name matches, "*" standing for any run of characters, dots
// included:
//
//	dispatcher.Listen("monitor.*", audit)   // monitor.down, monitor.up.slow
//	dispatcher.Listen("monitor_*", audit)   // monitor_down, monitor_recovered
//	dispatcher.Listen("*.failed", alert)    // job.failed, payment.failed
//
// An event's own listeners run first, then the matching patterns in the
// order they were registered, then the ListenAll listeners.
func (d *Dispatcher) Listen(eventName string, listener Listener) {
	d.listen(eventName, listener, strings.Contains(eventName, "*"))
}

// listen registers a listener under a name, or a pattern. The typed
// Listen registers exactly: a generic type's name - Box[*Order] - has a
// "*" in it that is not a pattern.
func (d *Dispatcher) listen(eventName string, listener Listener, pattern bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if pattern {
		d.patterns = append(d.patterns, patternListener{
			pattern:  eventName,
			matches:  compilePattern(eventName),
			listener: listener,
		})
		return
	}
	d.listeners[eventName] = append(d.listeners[eventName], listener)
}

// compilePattern turns a "*" pattern into a matcher: the literal parts in
// order, anything between them.
func compilePattern(pattern string) func(string) bool {
	parts := strings.Split(pattern, "*")
	return func(name string) bool {
		if !strings.HasPrefix(name, parts[0]) {
			return false
		}
		rest := name[len(parts[0]):]
		last := len(parts) - 1
		for _, part := range parts[1:last] {
			index := strings.Index(rest, part)
			if index < 0 {
				return false
			}
			rest = rest[index+len(part):]
		}
		return strings.HasSuffix(rest, parts[last])
	}
}

// ListenAll registers a listener invoked for every dispatched event,
// after the event's own listeners and the matching patterns - the same
// as Listen("*", listener). Used by cross-cutting consumers such as the
// broadcasting bridge.
func (d *Dispatcher) ListenAll(listener Listener) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.wildcards = append(d.wildcards, listener)
}

// Dispatch dispatches an event to all registered listeners. While the
// dispatcher is faked (see Fake) the event is recorded instead.
func (d *Dispatcher) Dispatch(event Event) error {
	if d.recordIfFaked(event) {
		return nil
	}
	name := event.Name()
	d.mu.RLock()
	listeners := d.listeners[name]
	if len(d.patterns) > 0 {
		// A copy: appending must not write into the registered slice.
		listeners = append([]Listener(nil), listeners...)
		for _, pattern := range d.patterns {
			if pattern.matches(name) {
				listeners = append(listeners, pattern.listener)
			}
		}
	}
	wildcards := d.wildcards
	d.mu.RUnlock()

	for _, listener := range listeners {
		if err := listener(event); err != nil {
			return err
		}
	}
	for _, listener := range wildcards {
		if err := listener(event); err != nil {
			return err
		}
	}
	return nil
}

// HasListeners checks if an event has listeners: its own, or a pattern
// that matches its name. Given a pattern, it reports whether that pattern
// was registered.
func (d *Dispatcher) HasListeners(eventName string) bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if len(d.listeners[eventName]) > 0 {
		return true
	}
	for _, pattern := range d.patterns {
		if pattern.pattern == eventName || pattern.matches(eventName) {
			return true
		}
	}
	return false
}

// Forget removes all listeners registered under a name - an event's own,
// or a pattern's.
func (d *Dispatcher) Forget(eventName string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.listeners, eventName)
	kept := d.patterns[:0]
	for _, pattern := range d.patterns {
		if pattern.pattern != eventName {
			kept = append(kept, pattern)
		}
	}
	// Clear the tail, so forgotten listeners can be collected.
	clear(d.patterns[len(kept):])
	d.patterns = kept
}

// ListenerCounts returns the number of listeners registered per event
// name - and per pattern, under the pattern - for `event:list` and for
// tests that assert wiring.
func (d *Dispatcher) ListenerCounts() map[string]int {
	d.mu.RLock()
	defer d.mu.RUnlock()

	counts := make(map[string]int, len(d.listeners)+len(d.patterns))
	for name, listeners := range d.listeners {
		counts[name] = len(listeners)
	}
	for _, pattern := range d.patterns {
		counts[pattern.pattern]++
	}
	return counts
}

// WildcardCount returns the number of listeners receiving every event.
func (d *Dispatcher) WildcardCount() int {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return len(d.wildcards)
}
