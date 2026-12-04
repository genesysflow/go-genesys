package notifications_test

import (
	"database/sql"
	"testing"

	"github.com/genesysflow/go-genesys/database/schema"
	"github.com/genesysflow/go-genesys/notifications"
	"github.com/genesysflow/go-genesys/queue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// team is a second kind of notifiable, whose ids overlap the customers'.
type team struct{ ID int64 }

func (t *team) RouteNotificationFor(channel string) any {
	if channel == "database" {
		return t.ID
	}
	return nil
}

func migratedNotificationDB(t *testing.T) (*sql.DB, *schema.Builder) {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	return db, schema.NewBuilder(db, "sqlite")
}

// The helper's table records the notifiable's type, so a customer and a
// team with the same id keep separate feeds.
func TestNotifiableTypeKeepsFeedsApart(t *testing.T) {
	db, builder := migratedNotificationDB(t)
	require.NoError(t, notifications.CreateNotificationsTable(builder))
	manager := notifications.New(notifications.WithDatabase("sqlite", &sqliteExecutor{db: db}, ""))

	user := &customer{ID: 7}
	group := &team{ID: 7}
	require.NoError(t, manager.Send(user, &invoicePaid{Amount: 1, channels: []string{"database"}}))
	require.NoError(t, manager.Send(group, &invoicePaid{Amount: 2, channels: []string{"database"}}))

	mine, err := manager.For(user)
	require.NoError(t, err)
	require.Len(t, mine, 1)
	assert.EqualValues(t, 1, mine[0].Data["amount"])
	assert.Equal(t, "customers", mine[0].NotifiableType)

	theirs, err := manager.UnreadFor(group)
	require.NoError(t, err)
	require.Len(t, theirs, 1)
	assert.EqualValues(t, 2, theirs[0].Data["amount"])

	require.NoError(t, manager.MarkAllAsRead(user))
	theirs, err = manager.UnreadFor(group)
	require.NoError(t, err)
	assert.Len(t, theirs, 1, "marking the customer's read leaves the team's alone")

	// A bare id still finds every row with that id.
	all, err := manager.For(7)
	require.NoError(t, err)
	assert.Len(t, all, 2)

	require.NoError(t, notifications.DropNotificationsTable(builder))
}

// A queued notification keeps the notifiable's type through the queue.
func TestQueuedNotificationKeepsTheNotifiableType(t *testing.T) {
	notifications.RegisterQueued[invoicePaid]()
	db, builder := migratedNotificationDB(t)
	require.NoError(t, notifications.CreateNotificationsTable(builder))
	manager := notifications.New(notifications.WithDatabase("sqlite", &sqliteExecutor{db: db}, ""))
	previous := notifications.Default()
	notifications.SetDefault(manager)
	t.Cleanup(func() { notifications.SetDefault(previous) })

	require.NoError(t, manager.SendQueued(queue.NewSyncQueue(), &team{ID: 3}, &invoicePaid{Amount: 5, channels: []string{"database"}}))

	stored, err := manager.For(&team{ID: 3})
	require.NoError(t, err)
	require.Len(t, stored, 1)
	assert.Equal(t, "teams", stored[0].NotifiableType)
	none, err := manager.For(&customer{ID: 3})
	require.NoError(t, err)
	assert.Empty(t, none)
}

// A table made before notifiable_type existed keeps working, keyed on
// the id - and the notifiable itself can be passed to read it.
func TestTableWithoutNotifiableTypeStillWorks(t *testing.T) {
	manager := notifications.New(notifications.WithDatabase("sqlite", newNotificationDB(t), ""))
	user := &customer{ID: 9}
	require.NoError(t, manager.Send(user, &invoicePaid{Amount: 3, channels: []string{"database"}}))

	stored, err := manager.For(user)
	require.NoError(t, err)
	require.Len(t, stored, 1)
	assert.Empty(t, stored[0].NotifiableType)
}
