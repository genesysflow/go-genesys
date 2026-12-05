# Events

## Typed events (recommended)

Any struct can be an event; the name is derived from its type:

```go
type OrderShipped struct {
    OrderID int
}

// Listen with full type safety — no assertions
events.Listen(dispatcher, func(e *OrderShipped) error {
    return notifyCustomer(e.OrderID)
})

// Dispatch
events.Emit(dispatcher, &OrderShipped{OrderID: 7})
```

Custom names are supported by implementing `events.Event`:

```go
func (e *OrderShipped) Name() string { return "orders.shipped" }
```

With `genesys.Configure`, listeners are registered in one place - the
`EventServiceProvider` of a Laravel application:

```go
genesys.Configure().WithEvents(func(dispatcher *events.Dispatcher) {
    events.Listen(dispatcher, listeners.QueuePublishing) // func(*events.PostPublished) error
})
```

## Name-based API

```go
dispatcher.Listen("orders.shipped", func(event events.Event) error {
    e := event.(*OrderShipped)
    ...
})
dispatcher.Dispatch(&OrderShipped{OrderID: 7})
dispatcher.HasListeners("orders.shipped")
dispatcher.Forget("orders.shipped")
```

## Wildcard listeners

A `*` in the name makes a pattern, as in Laravel: the listener receives
every event whose name matches, `*` standing for any run of characters,
dots included:

```go
dispatcher.Listen("orders.*", audit)    // orders.shipped, orders.refund.issued
dispatcher.Listen("monitor_*", page)    // monitor_down, monitor_recovered
dispatcher.Listen("*.failed", alert)    // job.failed, payment.failed
```

A typed event's name is its type's full name -
`example.com/app/events.OrderShipped` - so a pattern over typed events
reads `"example.com/app/events.Order*"`, or gives the events names of
their own with `Name()`.

`dispatcher.ListenAll(listener)` receives every event, like
`Listen("*", ...)`. An event's own listeners run first, then the
matching patterns in the order they were registered, then `ListenAll`'s.
`HasListeners`, `Forget` and `ListenerCounts` (what `event:list` shows)
count patterns too.

A name or pattern listener receives an `events.Event`. For an event sent
with `Emit` that is a wrapper; `events.Payload(event)` returns the struct
itself:

```go
dispatcher.Listen("example.com/app/events.*", func(event events.Event) error {
    if shipped, ok := events.Payload(event).(*OrderShipped); ok {
        log.Info("shipped", "order", shipped.OrderID)
    }
    return nil
})
```

## Facade

```go
import eventfacade "github.com/genesysflow/go-genesys/facades/event"

eventfacade.Dispatch(&OrderShipped{OrderID: 7})
events.Listen(eventfacade.Dispatcher(), handleOrderShipped)
```

Listener errors stop propagation and are returned to the dispatcher's
caller; keep listeners idempotent if you retry dispatches.

## Testing

`dispatcher.Fake()` records events instead of delivering them. Assert by
type - a misspelt type does not compile, where a misspelt name only
fails to match, and `AssertNotDispatched(t, "monitor_recoverd")` passes:

```go
dispatcher.Fake()
// ... the code under test ...

events.AssertDispatchedEvent[*OrderShipped](t, dispatcher, func(e *OrderShipped) bool {
    return e.OrderID == 7
})
events.AssertNotDispatchedEvent[*OrderCancelled](t, dispatcher)
events.AssertDispatchedEventCount[*OrderShipped](t, dispatcher, 1)
shipped := events.DispatchedOfType[*OrderShipped](dispatcher)
```

The type need not implement `events.Event` - a struct sent with `Emit`
is found by its type - and the pointer and the struct find the same
event. The name-based `AssertDispatched`, `AssertNotDispatched` and
`AssertDispatchedCount` remain for events that only have a name.
