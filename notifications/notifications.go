// Package notifications delivers notifications through multiple
// channels, Laravel's notification system. A notification declares its
// channels with Via and provides per-channel content through the
// optional ToMail/ToDatabase methods:
//
//	type InvoicePaid struct{ Amount int }
//
//	func (n *InvoicePaid) Via(_ notifications.Notifiable) []string {
//	    return []string{"mail", "database"}
//	}
//	func (n *InvoicePaid) ToMail(_ notifications.Notifiable) *mail.Message {
//	    return mail.NewMessage().Subject("Invoice paid").Text("Thanks!")
//	}
//	func (n *InvoicePaid) ToDatabase(_ notifications.Notifiable) map[string]any {
//	    return map[string]any{"amount": n.Amount}
//	}
//
//	manager.Send(user, &InvoicePaid{Amount: 100})
package notifications

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"sync"
	"sync/atomic"
	"time"

	"github.com/genesysflow/go-genesys/clock"
	"github.com/genesysflow/go-genesys/database"
	"github.com/genesysflow/go-genesys/mail"
	"github.com/genesysflow/go-genesys/query"
	"github.com/genesysflow/go-genesys/support"
)

// Notifiable is something that can receive notifications. Models
// typically route "mail" to their email column and "database" to their
// primary key.
type Notifiable interface {
	// RouteNotificationFor returns the address for a channel: an email
	// address for "mail", an identifier for "database". Returning nil
	// skips the channel.
	RouteNotificationFor(channel string) any
}

// Notification declares which channels a notification uses.
type Notification interface {
	Via(notifiable Notifiable) []string
}

// MailNotification provides the mail channel's message.
type MailNotification interface {
	ToMail(notifiable Notifiable) *mail.Message
}

// DatabaseNotification provides the database channel's payload.
type DatabaseNotification interface {
	ToDatabase(notifiable Notifiable) map[string]any
}

// Nameable overrides the stored notification name (defaults to the
// snake_cased type name).
type Nameable interface {
	NotificationName() string
}

// TypedNotifiable overrides what the database channel stores in the
// notifiable_type column. By default a model stores its table name -
// what a polymorphic (morph) column stores - so a user and a team with
// the same id keep separate feeds.
type TypedNotifiable interface {
	NotifiableType() string
}

// Sender sends a notification: a *Manager delivers it, a *Fake records
// it. Code that only sends can take a Sender, and a test hand it a Fake.
type Sender interface {
	Send(notifiable Notifiable, notification Notification) error
}

var (
	_ Sender = (*Manager)(nil)
	_ Sender = (*Fake)(nil)
)

// notifiableType is the notifiable_type a notifiable's rows are stored
// under, or "" for one that has none - an on-demand Route.
func notifiableType(notifiable Notifiable) string {
	if typed, ok := notifiable.(TypedNotifiable); ok {
		return typed.NotifiableType()
	}
	if _, ok := notifiable.(*route); ok {
		return ""
	}
	if table, err := database.TableNameOf(notifiable); err == nil {
		return table
	}
	return ""
}

// route is an on-demand notifiable for one-off addresses.
type route struct {
	channel string
	address any
}

func (r *route) RouteNotificationFor(channel string) any {
	if channel == r.channel {
		return r.address
	}
	return nil
}

// Route creates an on-demand notifiable for a single channel address:
//
//	manager.Send(notifications.Route("mail", "ops@example.com"), &ServerDown{})
func Route(channel string, address any) Notifiable {
	return &route{channel: channel, address: address}
}

// Manager sends notifications through its configured channels.
type Manager struct {
	mailer mail.Mailer

	// database channel dependencies (optional)
	driver   string
	executor query.Executor
	table    string

	// broadcast and webhook channel dependencies (optional)
	broadcaster Broadcaster
	httpClient  *http.Client

	// channels registered with Extend
	custom map[string]ChannelFunc
	mu     sync.RWMutex

	// fake records what would have been sent, while set (see Fake).
	fake *Fake

	// typeColumn records that the table has a notifiable_type column.
	// Only a yes is remembered: a migration may add it later.
	typeColumn atomic.Bool
}

// Option configures a Manager.
type Option func(*Manager)

// WithMailer enables the mail channel.
func WithMailer(mailer mail.Mailer) Option {
	return func(m *Manager) { m.mailer = mailer }
}

// WithDatabase enables the database channel. The table needs columns
// id, notifiable_id, name, data, read_at, created_at, and should have
// notifiable_type - CreateNotificationsTable makes it so. A table without
// notifiable_type still works, keyed on the id alone as before.
func WithDatabase(driver string, executor query.Executor, table string) Option {
	return func(m *Manager) {
		m.driver = driver
		m.executor = executor
		if table == "" {
			table = "notifications"
		}
		m.table = table
	}
}

// New creates a notification manager.
func New(options ...Option) *Manager {
	m := &Manager{}
	for _, option := range options {
		option(m)
	}
	return m
}

// Fake makes the manager record notifications instead of delivering
// them - Send, SendQueued, and queued notifications a worker hands it -
// and returns the Fake to assert against, Laravel's Notification::fake().
// Every holder of the manager sees it: the notify facade, the container,
// workers. Unfake ends it; notify.Fake(t) does both for a test.
func (m *Manager) Fake() *Fake {
	fake := NewFake()
	m.mu.Lock()
	m.fake = fake
	m.mu.Unlock()
	return fake
}

// Unfake returns the manager to delivering notifications.
func (m *Manager) Unfake() {
	m.mu.Lock()
	m.fake = nil
	m.mu.Unlock()
}

// faked returns the Fake recording in place of delivery, or nil.
func (m *Manager) faked() *Fake {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.fake
}

// Send delivers the notification on every channel it declares.
func (m *Manager) Send(notifiable Notifiable, notification Notification) error {
	if fake := m.faked(); fake != nil {
		return fake.Send(notifiable, notification)
	}
	for _, channel := range notification.Via(notifiable) {
		if err := m.sendOn(channel, notifiable, notification); err != nil {
			return fmt.Errorf("notifications: channel %s: %w", channel, err)
		}
	}
	return nil
}

func (m *Manager) sendOn(channel string, notifiable Notifiable, notification Notification) error {
	switch channel {
	case "mail":
		return m.sendMail(notifiable, notification)
	case "database":
		return m.sendDatabase(notifiable, notification)
	case "broadcast":
		return m.sendBroadcast(notifiable, notification)
	case "webhook":
		return m.sendWebhook(notifiable, notification)
	default:
		if fn, ok := m.customChannel(channel); ok {
			return fn(notifiable, notification)
		}
		// A channel nobody handles means a notification nobody receives,
		// which is worse than one that fails loudly.
		return fmt.Errorf("unknown channel (built in: mail, database, broadcast, webhook; register others with Extend)")
	}
}

// SetMailer replaces the mailer the mail channel delivers through.
//
// A manager built at boot holds the mailer that existed then; a test
// that swaps in an array mailer needs what the application sends to land
// in it, notifications included.
func (m *Manager) SetMailer(mailer mail.Mailer) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.mailer = mailer
}

// mailerFor returns the mailer to deliver through: this manager's, or
// the application's default when it was built without one.
func (m *Manager) mailerFor() mail.Mailer {
	m.mu.RLock()
	mailer := m.mailer
	m.mu.RUnlock()

	if mailer != nil {
		return mailer
	}
	return mail.DefaultMailer()
}

func (m *Manager) sendMail(notifiable Notifiable, notification Notification) error {
	mailer := m.mailerFor()
	if mailer == nil {
		return fmt.Errorf("no mailer configured (use notifications.WithMailer)")
	}
	mailable, ok := notification.(MailNotification)
	if !ok {
		return fmt.Errorf("%T does not implement ToMail", notification)
	}
	address := notifiable.RouteNotificationFor("mail")
	if address == nil {
		return nil // the notifiable opted out of this channel
	}
	email, ok := address.(string)
	if !ok || email == "" {
		return fmt.Errorf("mail route must be a non-empty string, got %T", address)
	}
	message := mailable.ToMail(notifiable)
	if message == nil {
		return nil
	}
	if len(message.Recipients()) == 0 {
		message.To(email)
	}
	return mailer.Send(message)
}

func (m *Manager) sendDatabase(notifiable Notifiable, notification Notification) error {
	if m.executor == nil {
		return fmt.Errorf("no database configured (use notifications.WithDatabase)")
	}
	storable, ok := notification.(DatabaseNotification)
	if !ok {
		return fmt.Errorf("%T does not implement ToDatabase", notification)
	}
	id := notifiable.RouteNotificationFor("database")
	if id == nil {
		return nil
	}
	data, err := json.Marshal(storable.ToDatabase(notifiable))
	if err != nil {
		return err
	}
	row := map[string]any{
		"notifiable_id": fmt.Sprint(id),
		"name":          nameFor(notification),
		"data":          string(data),
		"read_at":       nil,
		"created_at":    clock.Now().UTC(),
	}
	if typ := notifiableType(notifiable); typ != "" {
		hasType, err := m.hasTypeColumn()
		if err != nil {
			return err
		}
		if hasType {
			row["notifiable_type"] = typ
		}
	}
	return query.New(m.driver, m.executor).Table(m.table).Insert(row)
}

// hasTypeColumn reports whether the table has a notifiable_type column;
// one made before the column was introduced does not, and is written and
// read by id alone, as it always was. A probe that fails is an error,
// never taken for a missing column: that would drop the type from what
// is written and read, mixing up two models' notifications.
func (m *Manager) hasTypeColumn() (bool, error) {
	if m.typeColumn.Load() {
		return true, nil
	}
	sql, bindings := query.New(m.driver, m.executor).Table(m.table).WhereRaw("1 = 0").ToSQL()
	rows, err := m.executor.Query(sql, bindings...)
	if err != nil {
		return false, fmt.Errorf("notifications: reading the columns of %s: %w", m.table, err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return false, fmt.Errorf("notifications: reading the columns of %s: %w", m.table, err)
	}
	for _, column := range columns {
		if column == "notifiable_type" {
			m.typeColumn.Store(true)
			return true, nil
		}
	}
	return false, nil
}

// owner resolves what the reading methods were given: a Notifiable - a
// model - names its id and its type; anything else is an id.
func owner(notifiable any) (id string, typ string) {
	if n, ok := notifiable.(Notifiable); ok {
		if routed := n.RouteNotificationFor("database"); routed != nil {
			return fmt.Sprint(routed), notifiableType(n)
		}
	}
	return fmt.Sprint(notifiable), ""
}

// whereOwner narrows a query to a notifiable's rows: by id, and by type
// when the type is known and the table records it. Rows stored before
// the table had the column (a NULL type) still belong to the id.
func (m *Manager) whereOwner(builder *query.Builder, notifiable any) (*query.Builder, error) {
	id, typ := owner(notifiable)
	builder.Where("notifiable_id", id)
	if typ == "" {
		return builder, nil
	}
	hasType, err := m.hasTypeColumn()
	if err != nil {
		return nil, err
	}
	if hasType {
		builder.WhereGroup(func(q *query.Builder) {
			q.Where("notifiable_type", typ).OrWhereGroup(func(q *query.Builder) {
				q.WhereNull("notifiable_type")
			})
		})
	}
	return builder, nil
}

// nameFor resolves the stored notification name.
func nameFor(notification Notification) string {
	if nameable, ok := notification.(Nameable); ok {
		return nameable.NotificationName()
	}
	t := reflect.TypeOf(notification)
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return support.ToSnakeCase(t.Name())
}

// Stored is a database notification row.
type Stored struct {
	ID           int64  `json:"id"`
	NotifiableID string `json:"notifiable_id"`
	// NotifiableType is the notifiable's type (see TypedNotifiable); empty
	// for a table without the column, or a row stored before it.
	NotifiableType string         `json:"notifiable_type,omitempty"`
	Name           string         `json:"name"`
	Data           map[string]any `json:"data"`
	ReadAt         *time.Time     `json:"read_at"`
	CreatedAt      time.Time      `json:"created_at"`
}

// For returns all database notifications for a notifiable, newest first.
// Pass the notifiable itself - the user model - and the rows are those
// stored for its id and its type, so a team with the same id as a user
// does not share the user's feed. Given a bare id, every row with that
// id is returned, whatever its type.
func (m *Manager) For(notifiableID any) ([]Stored, error) {
	return m.list(notifiableID, false)
}

// UnreadFor returns unread database notifications, newest first. Like
// For, it takes the notifiable itself, or a bare id.
func (m *Manager) UnreadFor(notifiableID any) ([]Stored, error) {
	return m.list(notifiableID, true)
}

func (m *Manager) list(notifiableID any, unreadOnly bool) ([]Stored, error) {
	if m.executor == nil {
		return nil, fmt.Errorf("notifications: no database configured")
	}
	builder, err := m.whereOwner(query.New(m.driver, m.executor).Table(m.table), notifiableID)
	if err != nil {
		return nil, err
	}
	builder.OrderByDesc("created_at").OrderByDesc("id")
	if unreadOnly {
		builder.WhereNull("read_at")
	}
	rows, err := builder.Get()
	if err != nil {
		return nil, err
	}

	stored := make([]Stored, 0, len(rows))
	for _, row := range rows {
		item := Stored{
			NotifiableID: fmt.Sprint(row["notifiable_id"]),
			Name:         fmt.Sprint(row["name"]),
		}
		switch typ := row["notifiable_type"].(type) {
		case string:
			item.NotifiableType = typ
		case []byte:
			item.NotifiableType = string(typ)
		}
		if id, ok := row["id"].(int64); ok {
			item.ID = id
		}
		if raw, ok := row["data"].(string); ok {
			json.Unmarshal([]byte(raw), &item.Data)
		}
		if raw, ok := row["data"].([]byte); ok {
			json.Unmarshal(raw, &item.Data)
		}
		if created, ok := scanTime(row["created_at"]); ok {
			item.CreatedAt = created
		}
		if read, ok := scanTime(row["read_at"]); ok {
			item.ReadAt = &read
		}
		stored = append(stored, item)
	}
	return stored, nil
}

// scanTime converts a driver-returned timestamp column: postgres hands
// back time.Time, sqlite a string, mysql []byte.
func scanTime(v any) (time.Time, bool) {
	switch t := v.(type) {
	case time.Time:
		return t, true
	case string:
		return parseTimeString(t)
	case []byte:
		return parseTimeString(string(t))
	}
	return time.Time{}, false
}

func parseTimeString(s string) (time.Time, bool) {
	for _, layout := range []string{
		time.RFC3339Nano,
		"2006-01-02 15:04:05.999999999-07:00",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05",
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// MarkAsRead stamps a database notification as read.
func (m *Manager) MarkAsRead(id int64) error {
	if m.executor == nil {
		return fmt.Errorf("notifications: no database configured")
	}
	_, err := query.New(m.driver, m.executor).Table(m.table).
		Where("id", id).Update(map[string]any{"read_at": clock.Now().UTC()})
	return err
}

// MarkAllAsRead stamps all of a notifiable's notifications as read. Like
// For, it takes the notifiable itself, or a bare id.
func (m *Manager) MarkAllAsRead(notifiableID any) error {
	if m.executor == nil {
		return fmt.Errorf("notifications: no database configured")
	}
	builder, err := m.whereOwner(query.New(m.driver, m.executor).Table(m.table), notifiableID)
	if err != nil {
		return err
	}
	_, err = builder.WhereNull("read_at").Update(map[string]any{"read_at": clock.Now().UTC()})
	return err
}
