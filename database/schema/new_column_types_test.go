package schema

import (
	"testing"

	"github.com/genesysflow/go-genesys/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTypesBlueprint() *Blueprint {
	bp := NewBlueprint("events")
	bp.create = true
	bp.Date("starts_on")
	bp.JSON("meta").Nullable()
	bp.UUID("uid").Unique()
	bp.Enum("status", "draft", "it's live").Default("draft")
	return bp
}

func TestNewColumnTypesPerDriver(t *testing.T) {
	cases := map[string][]string{
		"sqlite": {
			"`starts_on` DATE NOT NULL",
			"`meta` TEXT,",
			"`uid` VARCHAR(36) NOT NULL UNIQUE",
			"`status` VARCHAR(255) NOT NULL DEFAULT 'draft' CHECK (`status` IN ('draft', 'it''s live'))",
		},
		"pgsql": {
			`"starts_on" DATE NOT NULL`,
			`"meta" JSONB,`,
			`"uid" UUID NOT NULL UNIQUE`,
			`"status" VARCHAR(255) NOT NULL DEFAULT 'draft' CHECK ("status" IN ('draft', 'it''s live'))`,
		},
		"mysql": {
			"`starts_on` DATE NOT NULL",
			"`meta` JSON,",
			"`uid` CHAR(36) NOT NULL UNIQUE",
			"`status` ENUM('draft', 'it''s live') NOT NULL DEFAULT 'draft'",
		},
	}
	for driver, want := range cases {
		t.Run(driver, func(t *testing.T) {
			sql := NewGrammar(driver).CompileCreate(newTypesBlueprint())
			for _, w := range want {
				assert.Contains(t, sql, w)
			}
		})
	}
}

func TestNewColumnTypesInAlterAndModify(t *testing.T) {
	bp := NewBlueprint("events")
	bp.AddDate("ends_on").Nullable()
	bp.AddJSON("extra").Nullable()
	bp.AddUUID("ref").Nullable()
	bp.AddEnum("tier", "free", "pro").Default("free")

	sqlite, err := NewGrammar("sqlite").CompileAlter(bp)
	require.NoError(t, err)
	assert.Equal(t, []string{
		"ALTER TABLE `events` ADD COLUMN `ends_on` DATE",
		"ALTER TABLE `events` ADD COLUMN `extra` TEXT",
		"ALTER TABLE `events` ADD COLUMN `ref` VARCHAR(36)",
		"ALTER TABLE `events` ADD COLUMN `tier` VARCHAR(255) NOT NULL DEFAULT 'free' CHECK (`tier` IN ('free', 'pro'))",
	}, sqlite)

	mysql, err := NewGrammar("mysql").CompileAlter(bp)
	require.NoError(t, err)
	assert.Contains(t, mysql[3], "ENUM('free', 'pro') NOT NULL DEFAULT 'free'")

	modify := NewBlueprint("events")
	modify.ModifyColumn("payload").JSON()
	modify.ModifyColumn("ref").UUID()
	modify.ModifyColumn("day").Date()
	pg, err := NewGrammar("pgsql").CompileAlter(modify)
	require.NoError(t, err)
	assert.Equal(t, []string{
		`ALTER TABLE "events" ALTER COLUMN "payload" TYPE JSONB`,
		`ALTER TABLE "events" ALTER COLUMN "ref" TYPE UUID`,
		`ALTER TABLE "events" ALTER COLUMN "day" TYPE DATE`,
	}, pg)
}

// On SQLite the columns behave as declared: the JSON document 123 stays
// text (a JSON declared type would have NUMERIC affinity), and an enum
// rejects a value outside its list.
func TestNewColumnTypesOnSQLite(t *testing.T) {
	db := newSchemaTestDB(t)
	require.NoError(t, NewBuilder(db, "sqlite").Create("events", func(bp *Blueprint) {
		bp.ID()
		bp.Date("starts_on")
		bp.JSON("meta")
		bp.UUID("uid")
		bp.Enum("status", "draft", "live")
	}))

	_, err := db.Exec(`INSERT INTO events (starts_on, meta, uid, status) VALUES ('2026-12-04', '123', 'a3bb189e-8bf9-3888-9912-ace4e6543002', 'live')`)
	require.NoError(t, err)
	var kind, day string
	require.NoError(t, db.QueryRow(`SELECT typeof(meta), date(starts_on) FROM events`).Scan(&kind, &day))
	assert.Equal(t, "text", kind)
	assert.Equal(t, "2026-12-04", day)

	_, err = db.Exec(`INSERT INTO events (starts_on, meta, uid, status) VALUES ('2026-12-04', '{}', 'x', 'archived')`)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "CHECK constraint failed")
}

// The PostgreSQL types are real: JSONB takes a document, UUID a UUID,
// and the enum's CHECK refuses a value outside its list.
func TestNewColumnTypesOnPostgres(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	pc, cleanup := testutil.SetupPostgresContainer(t)
	defer cleanup()
	manager := newTestDatabaseManager(pc)
	defer manager.Close()
	db := manager.Connection().DB()

	builder := NewBuilder(db, "postgres")
	_ = builder.DropIfExists("typed_events")
	require.NoError(t, builder.Create("typed_events", func(bp *Blueprint) {
		bp.ID()
		bp.Date("starts_on")
		bp.JSON("meta")
		bp.UUID("uid")
		bp.Enum("status", "draft", "live")
	}))
	defer func() { _ = builder.DropIfExists("typed_events") }()

	_, err := db.Exec(`INSERT INTO typed_events (starts_on, meta, uid, status) VALUES ($1, $2, $3, $4)`,
		"2026-12-04", `{"a": 1}`, "a3bb189e-8bf9-3888-9912-ace4e6543002", "live")
	require.NoError(t, err)
	var a int
	require.NoError(t, db.QueryRow(`SELECT (meta->>'a')::int FROM typed_events`).Scan(&a))
	assert.Equal(t, 1, a)

	_, err = db.Exec(`INSERT INTO typed_events (starts_on, meta, uid, status) VALUES ($1, $2, $3, $4)`,
		"2026-12-04", `{}`, "a3bb189e-8bf9-3888-9912-ace4e6543003", "archived")
	require.Error(t, err)
	_, err = db.Exec(`INSERT INTO typed_events (starts_on, meta, uid, status) VALUES ($1, $2, $3, $4)`,
		"2026-12-04", `{}`, "not-a-uuid", "draft")
	require.Error(t, err)
}

// MySQL reads a backslash in a string literal as an escape, so an enum
// label with one is written with it doubled and stored as declared.
func TestMySQLEnumKeepsBackslashesInLabels(t *testing.T) {
	bp := NewBlueprint("paths")
	bp.create = true
	bp.Enum("sep", `a\tb`, `it's`)

	assert.Contains(t, NewGrammar("mysql").CompileCreate(bp), "`sep` ENUM('a\\\\tb', 'it''s')")
	assert.Contains(t, NewGrammar("sqlite").CompileCreate(bp), "IN ('a\\tb', 'it''s')", "standard SQL keeps a backslash as it is")
}
