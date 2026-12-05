# Notifications

Notifications deliver a single message through multiple channels — an
email and a database record for an in-app feed, from one definition.

## Defining a notification

A notification declares its channels with `Via` and provides per-channel
content with `ToMail` / `ToDatabase`:

```go
type InvoicePaid struct{ Amount int }

func (n *InvoicePaid) Via(_ notifications.Notifiable) []string {
    return []string{"mail", "database"}
}

func (n *InvoicePaid) ToMail(_ notifications.Notifiable) *mail.Message {
    return mail.NewMessage().Subject("Invoice paid").Text("Thanks!")
}

func (n *InvoicePaid) ToDatabase(_ notifications.Notifiable) map[string]any {
    return map[string]any{"amount": n.Amount}
}
```

## Receiving notifications

Anything can receive notifications by routing each channel:

```go
func (u *User) RouteNotificationFor(channel string) any {
    switch channel {
    case "mail":
        return u.Email
    case "database":
        return u.ID
    }
    return nil // returning nil skips the channel
}
```

Send through the manager (or the `notify` facade once the
`NotificationServiceProvider` is registered):

```go
notify.Send(user, &InvoicePaid{Amount: 100})

// One-off address without a model:
notify.Send(notifications.Route("mail", "ops@example.com"), &ServerDown{})
```

## The database channel

The database channel stores JSON payloads in a `notifications` table.
Create it in a migration with the helper:

```go
func (m *CreateNotificationsTable) Up(builder *schema.Builder) error {
    return notifications.CreateNotificationsTable(builder)
}

func (m *CreateNotificationsTable) Down(builder *schema.Builder) error {
    return notifications.DropNotificationsTable(builder)
}
```

which makes:

```sql
CREATE TABLE notifications (
    id              INTEGER PRIMARY KEY,
    notifiable_type VARCHAR(255),          -- NULL for an on-demand Route
    notifiable_id   VARCHAR(255) NOT NULL,
    name            VARCHAR(255) NOT NULL,
    data            TEXT         NOT NULL,
    read_at         TIMESTAMP,
    created_at      TIMESTAMP    NOT NULL
);
-- indexed on (notifiable_type, notifiable_id)
```

Both helpers take a table name when the manager uses another one.

`notifiable_type` keeps the feeds of different kinds of notifiable apart:
a user and a team that share an id do not see each other's
notifications. A model stores its table name - what a polymorphic column
stores - unless it implements `NotifiableType() string`
(`notifications.TypedNotifiable`). A queued notification carries the
type through the queue.

Build feeds with the read/unread helpers, passing the notifiable itself
so its type is part of the lookup:

```go
items, _ := notify.UnreadFor(user)   // newest first
notify.MarkAsRead(items[0].ID)
notify.MarkAllAsRead(user)
```

Given a bare id (`notify.UnreadFor(user.ID)`) they match on the id alone,
whatever the type.

A table made before `notifiable_type` existed keeps working: the channel
notices the column is missing and stores and reads by id, as it always
did. To add it, a migration adds a nullable `notifiable_type` column;
rows stored before it (a NULL type) still belong to their id's feed.

The stored `name` defaults to the snake_cased type name
(`invoice_paid`); implement `NotificationName() string` to override it.

## Queued Notifications

`SendQueued` resolves each channel's route (email address, database id)
at dispatch time and pushes a serializable job, so any worker process
can deliver it. Register the notification type once:

```go
notifications.RegisterQueued[InvoicePaid]()

manager.SendQueued(q, user, &InvoicePaid{Amount: 100})
// ... a worker later delivers on every routed channel
```

Workers deliver through the manager installed by the
NotificationServiceProvider (`notifications.SetDefault`).

`SendQueued` resolves the routes when it is called and pushes them as
plain values, so a worker needs neither the notifiable nor its model.

## Channels

Built in: `mail`, `database`, `broadcast`, `webhook`.

```go
func (n *DeployFinished) Via(notifiable notifications.Notifiable) []string {
    return []string{"broadcast", "webhook"}
}

func (n *DeployFinished) ToBroadcast(notifiable notifications.Notifiable) notifications.BroadcastMessage {
    return notifications.BroadcastMessage{Event: "deploy.finished", Payload: map[string]any{"version": n.Version}}
}

// A Slack or Teams incoming webhook is just a URL to POST to.
func (n *DeployFinished) ToWebhook(notifiable notifications.Notifiable) notifications.WebhookMessage {
    return notifications.WebhookMessage{Payload: map[string]any{"text": "Deployed " + n.Version}}
}
```

`WebhookMessage` has three fields: `URL`, the endpoint to POST to;
`Payload`, encoded as the JSON body; and `Headers`, sent with it. The
broadcast channel's `BroadcastMessage` likewise has `Channel`, `Event`
and `Payload`.

The channel address comes from the notifiable's route
(`RouteNotificationFor("webhook")`) unless the message names its own -
a `URL` set on the `WebhookMessage` wins over the route:

```go
return notifications.WebhookMessage{
    URL:     "https://hooks.slack.com/services/T000/B000/XXXX",
    Payload: map[string]any{"text": "Deployed " + n.Version},
    Headers: map[string]string{"X-Deploy": n.Version},
}
``` A
webhook answering with a non-2xx status fails the send rather than
reporting a delivery that did not happen, and the post is bounded by a
timeout so a hung endpoint cannot wedge the sender.

Channels of your own:

```go
manager.Extend("sms", func(n notifications.Notifiable, notification notifications.Notification) error {
    return twilio.Send(n.RouteNotificationFor("sms").(string), ...)
})
```

An unhandled channel is an error: a notification nobody receives is worse
than one that fails loudly.

## Testing

A manager built at boot holds the mailer that existed then, so a test
that swaps in an array mailer points the manager at it too - otherwise
what a notification sends never lands in the array:

```go
mailer := mail.NewArrayMailer(mail.Config{FromAddress: "hello@example.com"})
mail.SetDefaultMailer(mailer)
container.MustResolve[*notifications.Manager](app).SetMailer(mailer)
```

A manager built without a mailer falls back to the application's default
one rather than refusing to send.

`notify.Fake(t)` stops the application's notifications being delivered
until the test ends, and records them instead - Laravel's
`Notification::fake()`:

```go
sent := notify.Fake(t)

// ... the code under test calls notify.Send, or manager.Send, or SendQueued ...

sent.AssertSentCount(t, 1)
sent.AssertSentTo(t, "ada@example.com")
notifications.AssertSent[InvoicePaid](t, sent, func(n *InvoicePaid) bool { return n.Amount == 100 })
notifications.AssertNotSent[PasswordChanged](t, sent)
```

It fakes the manager itself (`manager.Fake()`, ended by
`manager.Unfake()`), so everything that reaches it is recorded: the
facade, the manager resolved from the container, `SendQueued`, and a
worker delivering a queued notification. A queued notification is
recorded as sent, as Laravel's fake does. The manager is shared by the
whole process, so a test that fakes it must not run in parallel with one
that sends for real.

Code that only sends can take a `notifications.Sender` - which
`*notifications.Manager` and `*notifications.Fake` both are - and a test
hands it `notifications.NewFake()` directly.
