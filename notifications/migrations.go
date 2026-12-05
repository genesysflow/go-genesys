package notifications

import "github.com/genesysflow/go-genesys/database/schema"

// CreateNotificationsTable creates the table the database channel stores
// notifications in - Laravel's `notifications:table` - for an
// application's migration to call:
//
//	func (m *CreateNotificationsTable) Up(builder *schema.Builder) error {
//	    return notifications.CreateNotificationsTable(builder)
//	}
//
// A table name may be given when WithDatabase (or the
// NotificationServiceProvider's Table) uses another one.
func CreateNotificationsTable(builder *schema.Builder, table ...string) error {
	return builder.Create(tableName(table), func(t *schema.Blueprint) {
		t.BigIncrements("id")
		// What a polymorphic column stores: the model's table, unless it
		// says otherwise (TypedNotifiable). Null for an on-demand Route.
		t.String("notifiable_type", 255).Nullable()
		t.String("notifiable_id", 255)
		t.String("name", 255)
		t.Text("data")
		t.Timestamp("read_at").Nullable()
		t.Timestamp("created_at")
		t.Index("notifiable_type", "notifiable_id")
	})
}

// DropNotificationsTable drops the table CreateNotificationsTable made.
func DropNotificationsTable(builder *schema.Builder, table ...string) error {
	return builder.DropIfExists(tableName(table))
}

func tableName(table []string) string {
	if len(table) > 0 && table[0] != "" {
		return table[0]
	}
	return "notifications"
}
