package migrations

import "github.com/genesysflow/go-genesys/database/schema"

// AddRememberTokenToUsers gives users the column "remember me" keeps its
// token in. The ORM user provider reads and writes it itself, stored
// hashed (a SHA-256 hex digest), so the model needs no field for it.
type AddRememberTokenToUsers struct{}

// Name returns the migration name.
func (m *AddRememberTokenToUsers) Name() string {
	return "2026_12_04_000000_add_remember_token_to_users"
}

// Up runs the migration.
func (m *AddRememberTokenToUsers) Up(builder *schema.Builder) error {
	return builder.Table("users", func(table *schema.Blueprint) {
		table.AddString("remember_token", 100).Nullable()
	})
}

// Down reverses the migration.
func (m *AddRememberTokenToUsers) Down(builder *schema.Builder) error {
	return builder.Table("users", func(table *schema.Blueprint) {
		table.DropColumn("remember_token")
	})
}
