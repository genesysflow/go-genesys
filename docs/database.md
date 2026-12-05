# Database

## Configuration

```yaml
# config/database.yaml
default: pgsql
connections:
  pgsql:
    driver: pgsql
    host: ${DB_HOST:-localhost}
    database: ${DB_DATABASE:-myapp}
    username: ${DB_USERNAME:-postgres}
    password: ${DB_PASSWORD:-}
  sqlite:
    driver: sqlite
    database: storage/database.sqlite
```

### SQLite connection defaults

`database` is a path (`storage/database.sqlite`, `:memory:`) or a URI
(`file:app.db?mode=rwc`). Every SQLite connection the framework opens
adds these driver parameters, unless the DSN already sets them:

| Parameter | Effect |
|---|---|
| `_time_format=sqlite`, `_timezone=UTC` | `time.Time` values are written as `2026-12-04 19:26:26.5+00:00` in UTC, as columns and as bound arguments. SQLite's `date()`/`datetime()` read this form, and it compares correctly as text. Rows written in the older Go `String()` form (`2026-12-04 19:26:26 +0000 UTC`) still read back. |
| `_busy_timeout=5000` | A connection waits up to 5s for another one's lock, a second queue worker say, instead of failing at once with `SQLITE_BUSY`. |
| `_foreign_keys=1` | Only with `foreign_key_constraints: true`. Set on every pooled connection. |

To change one, set it yourself, for example
`database: storage/app.db?_busy_timeout=15000`. WAL mode is not turned
on for you, because it is a lasting change to the database file. Add
`?_journal_mode=WAL` to opt in.

Old time rows read back, but SQL sees them as text in the old format
until they are written again: `date()` returns NULL for them, an
equality `Where` on one no longer matches, and range comparisons and
cursor pagination can misplace a row whose offset was not UTC. Convert
an existing database before relying on those. To convert a column in
place, run
`UPDATE t SET col = strftime('%Y-%m-%d %H:%M:%S+00:00', substr(col, 1, 19))`,
but only if every value was written in UTC. To keep writing the old
form instead, set both options empty: `?_time_format=&_timezone=`.

On SQLite the query builder and the schema builder quote identifiers
with backticks (`` `title` ``), as on MySQL. SQLite reads a
double-quoted name that matches no column as a string literal, so a
misspelt `"titel"` used to silently match nothing. A misspelt
`` `titel` `` is always an error (`no such column: titel`), wherever
the builder names a column: select, where, group, order, update,
indexes. Raw SQL you write keeps SQLite's own rules. To make SQLite
refuse double-quoted strings there too, add `?_dqs=0` to the DSN. Only
do that on a database whose views and triggers use single-quoted
strings, because a view or trigger body with a double-quoted literal
fails under it.

## Query builder

```go
import "github.com/genesysflow/go-genesys/facades/db"

rows, err := db.Table("users").Get()                  // []map[string]any
row, err := db.Table("users").Where("id", 1).First()  // query.ErrNoRows when missing

rows, err = db.Table("users").
    Select("id", "name").
    Where("age", ">", 18).
    OrWhere("admin", true).
    WhereIn("role", "editor", "admin").
    WhereNull("deleted_at").
    WhereGroup(func(q *query.Builder) {          // WHERE ... AND (x OR y)
        q.Where("a", 1).OrWhere("b", 2)
    }).
    Join("teams", "users.team_id", "=", "teams.id").
    GroupBy("teams.name").
    Having("count", ">", 3).
    OrderByDesc("created_at").
    Limit(10).Offset(20).
    Get()

// Raw expressions, with ? bindings, where a column will not do
rows, err = db.Table("clicks").
    SelectRaw("date(created_at) AS day", "COUNT(*) AS clicks").
    WhereRaw("created_at >= ?", since).
    GroupByRaw("date(created_at)").
    HavingRaw("COUNT(*) > ?", 10).   // OrHavingRaw joins with OR
    OrderByRaw("day DESC").          // takes no bindings
    Get()

// Aggregates and helpers
count, err := db.Table("users").Count()
avg, err := db.Table("orders").Avg("total")
names, err := db.Table("users").Pluck("name")
exists, err := db.Table("users").Where("email", email).Exists()

// Writes
err = db.Table("users").Insert(map[string]any{"name": "Ada"})
id, err := db.Table("users").InsertGetID(map[string]any{"name": "Ada"})
n, err := db.Table("users").Where("id", 1).Update(map[string]any{"name": "Grace"})
n, err = db.Table("logins").Where("user_id", 1).Increment("count")
n, err = db.Table("users").Where("active", false).Delete()

// Pagination
page, err := db.Table("users").OrderBy("id").Paginate(2, 15)
// page.Data, page.Total, page.PerPage, page.CurrentPage, page.LastPage
```

## ORM

Embed `database.Model` to get `ID`, `CreatedAt`, `UpdatedAt`:

```go
type User struct {
    database.Model
    Name  string `db:"name" json:"name"`
    Email string `db:"email" json:"email"`
}
```

Table names are inferred (`User` → `users`, `BlogPost` → `blog_posts`);
override with `func (User) TableName() string`.

```go
// CRUD (timestamps and ID handled automatically)
user := &User{Name: "Ada", Email: "ada@example.com"}
err := database.Create(user)
err = database.Save(user)         // insert when ID == 0, else update
err = database.Update(user)
err = database.Delete[User](user.ID)

found, err := database.Find[User](1)        // database.ErrNotFound when missing
first, err := database.FirstWhere[User]("email", "ada@example.com")
all, err := database.All[User]()

// Typed queries
adults, err := database.Query[User]().
    Where("age", ">=", 18).
    OrderBy("name").
    Get()

page, err := database.Query[User]().Latest().Paginate(1, 15) // typed paginator
```

### Pagination links

`ModelPaginator`, `query.Paginator` and `query.SimplePaginator` build
their page links from the current request's URL. Each link sets the
`page` parameter and keeps every other one, so a filtered or sorted
listing stays filtered and sorted:

```go
page, err := database.Query[Post]().Where("draft", false).Paginate(ctx.QueryInt("page", 1), 20)
here := ctx.Request().FullURL()

page.HasPages()             // more than one page
page.HasMorePages()         // a next page exists (OnLastPage is the opposite)
page.HasPrevious()          // a previous page exists (OnFirstPage is the opposite)
page.NextPageURL(here)      // "" on the last page
page.PreviousPageURL(here)  // "" on the first page
page.PageURL(here, 5)
page.Window(2)              // page 10 of 20: [1 2 0 8 9 10 11 12 0 19 20]; 0 is a gap
```

In a template, with `here` passed in the view data:

```html
{{range .Page.Window 2}}
  {{if eq . 0}}…{{else}}<a href="{{$.Page.PageURL $.Here .}}">{{.}}</a>{{end}}
{{end}}
{{with .Page.NextPageURL .Here}}<a href="{{.}}" rel="next">Next</a>{{end}}
```

These are methods, so the JSON a paginator serializes to is unchanged.

## Table descriptors

Column and relation names are strings: `Where("slug", ...)`,
`With("Author")`. `genesys models` generates, beside your models, a
descriptor for each one that names them as fields instead:

```go
post, err := models.Posts.Query().
    Where(models.Posts.Slug, slug).
    With(models.Posts.Author, models.Posts.Tags).
    First()

_ = database.Load(post, models.Posts.Comments)
```

A renamed or removed field is then a compile error wherever it was
used. `models.Posts.Query()` is `database.Query[models.Post]()`, and
`models.Posts.TableName()` is the table.

Building a descriptor checks the model's `rel` and `db` tags as the
program starts, when the models package is initialised. Each of these
panics then, not on the first query that loads the relation:

- an unknown relation kind or cast;
- a relation on a field of the wrong shape, or pointing at a malformed
  model;
- a relation key that is not a `db` column of the model it belongs on.
  That covers `fk` and `ok`, a through relation's `sk`, the `<as>_id`
  column of a `morphOne`/`morphMany`, and both `<as>_id` and
  `<as>_type` on a `morphTo`. `rel:"belongsTo,fk:ownr_id"` is refused
  when the model has no `ownr_id` column.

Pivot and intermediate tables are not models, so nothing in the program
describes them. A misspelt `pivot`, `pfk`, `prk` or `through` table, or
the `fk` of a through relation, only fails when the query runs. Models
without a descriptor are checked when they are first used.

```bash
genesys models              # writes app/models/tables_gen.go
genesys models --check      # fails if it is out of date, for CI
```

A descriptor is written for every struct in the package that embeds
`database.Model`. It is also written for every exported struct that
says it maps a table: one with a `TableName()` method, or with a field
tagged `db` or `rel`. A struct that other structs of the package embed
is a set of shared columns, not a table, so it gets none. Neither does
a struct with none of those marks, since nothing tells it apart from a
plain Go type.

`make:model` regenerates the file. The models are read from source,
not compiled, so it can be regenerated after a change that broke the old
descriptors. Add `//go:generate genesys models .` to the models package
to regenerate with `go generate`, and a test that calls
`modelgen.Check("app/models")` to fail while it is stale.

## Transactions

```go
err := db.Transaction(func(tx contracts.Transaction) error {
    if _, err := tx.Exec("UPDATE accounts SET balance = balance - 100 WHERE id = $1", from); err != nil {
        return err
    }
    _, err := tx.Exec("UPDATE accounts SET balance = balance + 100 WHERE id = $1", to)
    return err // non-nil rolls back
})
```

## Migrations

```go
func (m *CreateUsersTable) Up(builder *schema.Builder) error {
    return builder.Create("users", func(table *schema.Blueprint) {
        table.ID()
        table.String("name", 255)
        table.String("email", 255).Unique()
        table.ForeignID("team_id")
        table.Foreign("team_id").References("id").On("teams").CascadeOnDelete()
        table.Index("email")
        table.Timestamps()
        table.SoftDeletes()
    })
}
```

Foreign key tables are inferred when omitted (`user_id` → `users.id`).
Run with `migrate`, undo with `migrate:rollback` / `migrate:reset`, rebuild
with `migrate:fresh`.

Migrations run in the order of the timestamp their name starts with
(`2026_12_04_192626_create_posts_table`). Two created in the same second
run in the order `WithMigrations` lists them, which `make:migration`
keeps in creation order, so a parent table created just before its
child still comes first. Names without a timestamp sort by name.

### Column types

| Method | SQLite | PostgreSQL | MySQL |
|---|---|---|---|
| `ID(name...)` | `INTEGER PRIMARY KEY AUTOINCREMENT` | `SERIAL PRIMARY KEY` | `INT AUTO_INCREMENT PRIMARY KEY` |
| `BigIncrements(name)` | `INTEGER PRIMARY KEY AUTOINCREMENT` | `BIGSERIAL PRIMARY KEY` | `BIGINT AUTO_INCREMENT PRIMARY KEY` |
| `String(name, length...)` | `VARCHAR(255)` | `VARCHAR(255)` | `VARCHAR(255)` |
| `Text(name)` | `TEXT` | `TEXT` | `TEXT` |
| `Integer(name)` | `INTEGER` | `INTEGER` | `INT` |
| `BigInteger(name)` | `INTEGER` | `BIGINT` | `BIGINT` |
| `ForeignID(name)` | `INTEGER` | `BIGINT` | `BIGINT UNSIGNED` |
| `Boolean(name)` | `BOOLEAN` | `BOOLEAN` | `TINYINT(1)` |
| `Decimal(name, precision, scale)` | `DECIMAL(p,s)` | `DECIMAL(p,s)` | `DECIMAL(p,s)` |
| `Float(name)` | `FLOAT` | `FLOAT` | `FLOAT` |
| `Date(name)` | `DATE` | `DATE` | `DATE` |
| `DateTime(name)` | `DATETIME` | `TIMESTAMP` | `DATETIME` |
| `Timestamp(name)` | `TIMESTAMP` | `TIMESTAMP` | `TIMESTAMP` |
| `JSON(name)` | `TEXT` | `JSONB` | `JSON` |
| `UUID(name)` | `VARCHAR(36)` | `UUID` | `CHAR(36)` |
| `Enum(name, values...)` | `VARCHAR(255)` + `CHECK (… IN (…))` | `VARCHAR(255)` + `CHECK (… IN (…))` | `ENUM(…)` |
| `Timestamps()` | nullable `created_at`, `updated_at` | | |
| `SoftDeletes()` | nullable `deleted_at` | | |

Columns are `NOT NULL` unless you chain `.Nullable()`. The other column
modifiers are `.Default(v)`, `.Unique()`, `.Index()` and `.Comment(text)`
(written on PostgreSQL and MySQL; SQLite has no column comments).
Table-level `Index(cols...)`, `Unique(cols...)`, `Primary(cols...)` and
`Foreign(col)` (with `.References`, `.On`, `.OnDelete`/`.OnUpdate`,
`.CascadeOnDelete`, `.NullOnDelete`, `.RestrictOnDelete`) declare
indexes and constraints. `AddColumn(name, type)` takes any type the
database understands.

Inside `builder.Table(...)`, which changes an existing table, use the
`Add*` forms instead: `AddString`, `AddText`, `AddInteger`,
`AddBigInteger`, `AddBoolean`, `AddDecimal`, `AddFloat`, `AddDate`,
`AddDateTime`, `AddTimestamp`, `AddJSON`, `AddUUID` and `AddEnum`. The
other changes are `DropColumn`, `RenameColumn`, `ModifyColumn(name)`
(chain the new type, such as `.String(100)` or `.JSON()`, and
`.Nullable()` or `.Default(v)`), `DropIndex`, `DropUnique` and
`DropPrimary`. SQLite cannot modify a column, drop a unique constraint
or drop a primary key; those return `schema.ErrUnsupportedOperation`
rather than doing nothing.

## Seeders & factories

```go
var userFactory = database.NewFactory(func(i int) *User {
    return &User{Name: fmt.Sprintf("User %d", i), Email: fmt.Sprintf("u%d@x.io", i)}
})

app.Register(&providers.SeedServiceProvider{
    Define: func(r *seed.Runner) {
        r.AddFunc("users", func() error {
            _, err := userFactory.Create(10)
            return err
        })
    },
})
```

Run all seeders with `db:seed`, or a subset with `db:seed --seeder users`.

## Relationships

Relations are declared with a `rel` struct tag; keys follow Laravel's
conventions unless overridden with `fk`/`ok`/`pivot`/`pfk`/`prk`:

```go
type User struct {
    database.Model
    Name  string  `db:"name"`
    Posts []*Post `rel:"hasMany"`      // posts.user_id
    Phone *Phone  `rel:"hasOne"`
}

type Post struct {
    database.Model
    UserID int64  `db:"user_id"`
    Author *User  `rel:"belongsTo,fk:user_id"`
    Tags   []*Tag `rel:"belongsToMany"` // pivot post_tag
}
```

Eager load with `With` — one batched query per relation, no N+1, with
nested paths — or lazily with `Load`/`LoadAll`:

```go
users, _ := database.Query[User]().With("Posts.Tags").Get()

user, _ := database.Find[User](1)
database.Load(user, "Posts", "Phone")
```

### Nullable foreign keys

An optional relation keeps its key in a pointer or a `sql.Null*` field,
with a nullable column (`table.ForeignID("team_id").Nullable()`):

```go
type Task struct {
    database.Model
    AssigneeID *int64 `db:"assignee_id"` // or sql.NullInt64
    Assignee   *User  `rel:"belongsTo,fk:assignee_id"`
}
```

Eager loading compares the value a key holds, not the field itself, so
a `*int64` or `sql.NullInt64` key matches the `int64` id it refers to
the same way an `int64` key would, in every relation kind. A NULL key
loads nothing: `task.Assignee` stays nil. It is also set back to nil
when a reload finds no match, so an earlier load never leaves a stale
value behind.

## Soft Deletes

Embed `database.SoftDeletes` to switch a model to soft deletion:

```go
type Document struct {
    database.Model
    database.SoftDeletes
    Title string `db:"title"`
}

database.Delete[Document](id)               // sets deleted_at
database.All[Document]()                    // hides trashed rows
database.Query[Document]().WithTrashed().Get()
database.Query[Document]().OnlyTrashed().Get()
database.Restore[Document](id)
database.ForceDelete[Document](id)          // actually removes the row
```

Eager loads exclude trashed related rows automatically. Reusable query
fragments compose with `Scope`:

```go
func Active(q *database.ModelQuery[User]) { q.Where("active", true) }
users, _ := database.Query[User]().Scope(Active).Get()
```

## Model Events & Observers

Models may implement lifecycle hooks; errors abort the operation and
pre-hooks may mutate the model before it is written:

```go
func (u *User) Creating() error { u.Slug = slugify(u.Name); return nil }
func (u *User) Saved() error    { return index.Update(u) }
```

External observers register per type:

```go
database.Observe(database.Observer[User]{
    Created: func(u *User) error { return sendWelcome(u) },
})
```

## Dirty Tracking

Models snapshot their state when fetched or saved. `Update` writes only
the changed columns — and skips the query entirely when nothing changed:

```go
user, _ := database.Find[User](1)
user.Name = "Ada Lovelace"
database.IsDirty(user)              // true
database.GetDirty(user)             // map[name:Ada Lovelace]
database.Update(user)               // UPDATE users SET name = ?, updated_at = ?
```

## Query Listener

`Listen` fires for every query executed through the manager's
connections — Laravel's `DB::listen`:

```go
manager.Listen(func(e database.QueryEvent) {
    if e.Duration > 100*time.Millisecond {
        log.Warn("slow query", "sql", e.SQL, "took", e.Duration)
    }
})
```

## Relation Existence Queries

`Has`/`WhereHas` filter parents by their relations using correlated
EXISTS subqueries (a pivot join for belongsToMany), with dotted nested
paths and soft-deleted related rows excluded:

```go
authors, _ := database.Query[Author]().Has("Posts").Get()
authors, _ = database.Query[Author]().DoesntHave("Posts").Get()

authors, _ = database.Query[Author]().
    WhereHas("Posts", func(posts *query.Builder) {
        posts.Where("published", true)
    }).Get()

// Authors with a post tagged "web":
authors, _ = database.Query[Author]().
    WhereHas("Posts.Tags", func(tags *query.Builder) {
        tags.Where("tags.name", "web")
    }).Get()
```

## Relationship Writes

Pivot tables are managed by relation name; ids and models both work:

```go
database.Attach(post, "Tags", tagGo, tagWeb) // idempotent
database.Detach(post, "Tags", tagGo)          // or Detach(post, "Tags") for all
database.Sync(post, "Tags", tagGo, tagRust)   // make the pivot exactly this set
database.Toggle(post, "Tags", tagGo)          // attach if missing, detach if present
```

They work on a `morphToMany` relation too, where the pivot also carries
the parent's type, so one tag table can label posts today and videos
tomorrow. Writes are scoped by that type: detaching a tag from a post
leaves another model's use of it alone.

Columns are quoted as identifiers wherever they are named - `Select`,
`Where`, `OrderBy`, `GroupBy` - so a client-chosen field list cannot
become SQL. An expression is explicit:

```go
builder.Select("customer_id").SelectRaw("SUM(total) AS revenue")
```

`SelectRaw`, `WhereRaw`, `GroupByRaw`, `HavingRaw`, `OrHavingRaw` and `OrderByRaw` take SQL, not data.
Never build one from client input; pass values through `Where`, which
binds them.

Values are always bind parameters - they travel apart from the statement,
so a value can never become SQL. Identifiers cannot be bound (no database
allows it), which is why they are quoted instead. See
[Security](security.md) for where that line falls.

`database.TableNameOf(value)` returns the table a value's model maps to,
where `TableNameFor[T]` needs a type - which is what a polymorphic column
has when all it holds is an interface.

Children are created through their relation, foreign key filled in:

```go
database.CreateFor(author, "Posts", &Article{Title: "New"})
database.Associate(article, "Author", author) // set belongsTo FK in memory
database.Update(article)
```

## Cursor Pagination

For infinite scroll and deep pagination, cursors beat OFFSET — no
rescan of skipped rows, stable under concurrent inserts:

```go
page, _ := database.Query[User]().Where("active", true).CursorPaginate(25, cursor)
// page.Data, page.NextCursor ("" on the last page)
```

Pages run in the order of a unique column, `id` unless you name
another: `CursorPaginate(25, cursor, "created_at")`. A time column's
cursor is bound as a `time.Time`, so the driver formats it the way it
stores the column - on SQLite, text compared as text.

The cursor comes from the client, so it can be tampered with or cut
short. One that does not decode is a `query.ErrMalformedCursor`
(check it with `errors.Is`). Returned from a handler as it is, it is
answered with **400 Bad Request**, not a 500.

## Chunking Large Tables

`Chunk` walks a table in keyset-ordered batches (delete-safe), `Each`
per row:

```go
database.Query[User]().Where("active", true).Chunk(500, func(users []User) error {
    return exportBatch(users)
})
```

## Transactions

`WithinTransaction` runs ORM operations all-or-nothing: pass the scope
to any helper and its write joins the transaction. An error or panic
rolls everything back; returning nil commits:

```go
err := database.WithinTransaction(func(tx *database.TxScope) error {
    order := &Order{Total: 100}
    if err := database.Create(order, tx); err != nil {
        return err
    }
    if err := database.CreateFor(order, "Items", &Item{SKU: "A1"}, tx); err != nil {
        return err
    }
    return database.AttachScoped(tx, order, "Tags", tag)
})
```

Every read/write helper takes the optional trailing scope
(`Query[T](tx)`, `Find`, `Create`, `Update`, `Save`, `Delete`,
`Restore`, `ForceDelete`, `FirstOrCreate`, `UpdateOrCreate`, ...);
pivot and lazy-load helpers use the `AttachScoped`/`LoadScoped` style
variants. Without a scope, helpers use the default connection exactly
as before.

## Context and cancellation

Pass the request's context to the ORM and its deadline stops the
query - `middleware.Timeout` sets one. Fiber does not cancel a request's
context when the client disconnects. `database.Context(ctx)` is a scope, so it
goes wherever a `tx` does:

```go
posts, err := models.Posts.Query(database.Context(ctx.Context())).Latest().Get()
err = database.Create(post, database.Context(ctx.Context()))

// or on a query already built
posts, err = database.Query[Post]().WithContext(ctx.Context()).Get()
```

Eager loads, chunks and pivot queries made from that query use the
same context, as does `LoadScoped` given the same scope, and with tracing on (`WithTracing`) each statement
is a span under the request.

`InTransaction` carries its transaction in the context instead of a
scope, so a helper that only takes a `context.Context` still joins it:

```go
err := database.InTransaction(ctx.Context(), func(ctx context.Context) error {
    if err := database.Create(order, database.Context(ctx)); err != nil {
        return err // rolls back
    }
    return chargeCard(ctx, order) // its queries join the transaction too
})
```

An `InTransaction` inside another, on the same connection, joins the
outer one. `InTransactionOn(ctx, "ledger", fn)` uses a named
connection; queries on other connections are not part of it.

## FirstOrCreate / UpdateOrCreate

```go
user, err := database.FirstOrCreate(map[string]any{"email": "a@x.io"},
    &User{Email: "a@x.io", Name: "Ada"})

user, err = database.UpdateOrCreate(map[string]any{"email": "a@x.io"},
    &User{Email: "a@x.io", Name: "New Name"}) // keeps id + created_at
```

Both are scope-aware; wrap them in `WithinTransaction` when concurrent
writers matter (the lookup and write are separate statements).

## MySQL / MariaDB

The `mysql` and `mariadb` drivers build `tcp` DSNs with
`parseTime=true` and use backtick quoting. Applications register the
driver themselves, mirroring how PostgreSQL works with lib/pq:

```go
import _ "github.com/go-sql-driver/mysql"
```

```yaml
# config/database.yaml
connections:
  mysql:
    driver: mysql
    host: ${DB_HOST:-localhost}
    port: 3306
    database: app
    username: ${DB_USERNAME:-root}
    password: ${DB_PASSWORD:-}
```

## Polymorphic inverse (morphTo)

The inverse of `morphMany`: the row names its own parent type, so the
field is an `any` and the type column decides what fills it.

```go
type Comment struct {
    database.Model
    Body            string `db:"body"`
    CommentableType string `db:"commentable_type"`
    CommentableID   int64  `db:"commentable_id"`
    Commentable     any    `db:"-" rel:"morphTo,as:commentable"`
}
```

Go cannot turn a stored string into a struct type, so every type a
`morphTo` can point at is registered once at boot:

```go
database.RegisterMorph[models.Post]()              // keyed by table name
database.RegisterMorphAs[models.Video]("video")    // or an explicit alias
```

Eager loading batches one query per distinct type. An unregistered type
or a deleted parent leaves the relation nil rather than failing the whole
load.

## Serializing a model

Struct tags are fixed at compile time, so a model with anything to hide
is rendered through `ToMap`:

```go
func (u *User) Hidden() []string { return []string{"password"} }
func (u *User) Appends() map[string]any {
    return map[string]any{"full_name": u.First + " " + u.Last}
}

return ctx.Resource(database.ToMap(user))
return ctx.Resource(database.ToMapSlice(users))
```

`Visible()` is the allow-list form: anything not named is dropped.

## Model helpers

```go
stored, err := database.Fresh(user)   // re-read, leaving user alone
err = database.Refresh(user)          // re-read in place
copy := database.Replicate(user, "email")  // unsaved copy, without email
same := database.Is(user, other)      // same type, same key
```

`Refresh` on a row that has since been deleted is an error, not a
silently stale model.

## Factory states

```go
var Users = database.NewFactory(func(i int) *models.User { ... })

inactive := Users.State(func(u *models.User) { u.Active = false })
mixed    := Users.Sequence(
    func(u *models.User) { u.Plan = "free" },
    func(u *models.User) { u.Plan = "pro" },
)

rows, err := mixed.Create(10)   // alternating plans
```

Both return a new factory, so one test's variation never leaks into
another's. Overrides passed at the call site win over states.
