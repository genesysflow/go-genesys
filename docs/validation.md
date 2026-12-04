# Validation & Form Requests

## Form requests

Define a struct with `validate` tags and bind it in one call:

```go
type StoreUserRequest struct {
    Name  string `json:"name" validate:"required,min=3,max=100"`
    Email string `json:"email" validate:"required,email"`
    Age   int    `json:"age" validate:"omitempty,min=18"`
}

func StoreUser(ctx *http.Context) error {
    req, err := http.ValidateRequest[StoreUserRequest](ctx)
    if err != nil {
        return err
    }
    // req is fully bound and valid here
}
```

Binding follows the request: JSON and form bodies for POST/PUT/PATCH, the
query string for GET/HEAD/DELETE (tag fields with `query:"name"` too for
query binding).

A failed validation returns an `*errors.ValidationError`. How it is
rendered depends on the client. API clients get Laravel's 422 shape:

```json
{
  "message": "The given data was invalid.",
  "errors": {
    "name": ["Name must be at least 3 characters"],
    "email": ["Email must be a valid email address"]
  }
}
```

A JSON body whose value for a field is of the wrong kind - `"garbage"`
for a `*time.Time`, `"ten"` for an `int` - fails the same way, filed
under the field's json name, every such field at once:

```json
{
  "message": "The given data was invalid.",
  "errors": {
    "expires_at": ["Expires At must be a date in RFC 3339 format, as 2006-01-02T15:04:05Z"],
    "limit": ["Limit must be an integer"]
  }
}
```

The request's `Authorize` is asked first, so a caller it refuses gets
the 403 and learns no field names, and no rule runs on a payload that
did not bind. A body that is not JSON, or not a JSON object, is still
`400 "The request payload could not be parsed."`.

A browser posting a form is redirected back to it instead, with the
messages and its input flashed to the session - so the form repopulates
and shows its errors, exactly as Laravel does:

```go
// The handler is unchanged: `return err` does the right thing for both.
req, err := http.ValidateRequest[StoreUserRequest](ctx)
if err != nil {
    return err
}
```

```html
{{if .errors.Has "email"}}<span>{{.errors.First "email"}}</span>{{end}}
<input name="email" value="{{.old.Get "email"}}">
```

The redirect needs a session to flash into; without session middleware
the 422 shape is used for browsers too, rather than a redirect that
silently loses the errors. Password fields are never flashed.

To redirect by hand:

```go
return ctx.Back("/users/create").
    WithErrors(err).
    WithInput().
    With("status", "Please fix the errors below.").
    Send()
```

## Typed rules

Rules can also be values instead of strings: each field named by
pointer, each rule a function, so a renamed field or a misspelt rule is a
compile error. Return `validation.Rules` from `Rules()`:

```go
import (
    "github.com/genesysflow/go-genesys/validation"
    "github.com/genesysflow/go-genesys/validation/rule"
)

type StorePostRequest struct {
    Title string `json:"title" form:"title"`
    Slug  string `json:"slug" form:"slug"`
    Body  string `json:"body" form:"body"`
}

func (r *StorePostRequest) Rules() validation.Rules {
    return validation.Rules{
        validation.Field(&r.Title, rule.Required().Message("Give the post a title."), rule.Between(3, 120)),
        validation.Field(&r.Slug, rule.Required(), rule.Max(140), rule.Unique(models.Posts, models.Posts.Slug)),
        validation.Field(&r.Body, rule.Required(), rule.Min(20)).As("post body"),
    }
}
```

Each rule is the tag it replaces - `rule.Max(140)` is `max=140` - so the
messages, translations and 422 body are exactly what the tags would
produce. Errors are filed under the field's json (or form) name.
`.Message(...)` replaces a rule's message for that field and `.As(...)`
renames the field in messages, in place of `Messages()` and
`Attributes()`.

Values known only at run time are escaped, so they cannot be read as
part of the rule: `rule.Unique(models.Posts, models.Posts.Slug).Ignore(current, models.Posts.Slug)`
works for a slug holding a dot or a comma. `rule.Unique` and
`rule.Exists` take anything with a `TableName()` - a generated model
descriptor ([Database](database.md#table-descriptors)) - and a column.

Rules: `Required`, `Optional`, `Min`, `Max`, `Between`, `Size`,
`GreaterThan`, `AtLeast`, `LessThan`, `AtMost`, `Email`, `URL`, `UUID`,
`Alpha`, `AlphaNum`, `Numeric`, `Boolean`, `In`, `Date`, `After`,
`Before`, `Prohibited`, `Unique`, `Exists`, and `Custom(name, param)`
for a rule registered with `RegisterValidation`.

Dates have rules of their own, in place of
`rule.Custom("datetime", "2006-01-02")` - go-playground's `datetime`
panics on a `time.Time` field:

```go
validation.Field(&r.DueOn, rule.Required(), rule.Date(time.DateOnly)),      // a string in that layout
validation.Field(&r.ExpiresAt, rule.Optional(), rule.After(clock.Now())),  // strictly after
validation.Field(&r.StartsAt, rule.Before(r.EndsAt)),                      // strictly before
```

`Date(layout)` takes Go's reference layout - `time.DateOnly`,
`time.RFC3339`, `"02/01/2006"`. A string field must parse with it; a
`time.Time` field already holds a date and passes. `After` and `Before`
take a `time.Time` field, or a string in RFC 3339, `2006-01-02T15:04:05`,
`2006-01-02 15:04:05` or `2006-01-02`. As tags they are
`date_format=2006-01-02`, `after=2026-01-01T00:00:00Z` and
`before=...`. Password confirmation compares a field with its
sibling, which only the struct tag can see: keep `validate:"confirmed"`
for it.

Declare `Rules` on the pointer receiver. On a value receiver `&r.Title`
points into a copy, and validation panics saying so.

### Fields a request may leave out

A PATCH that leaves `title` out means "keep it", one that sends
`"title": ""` means "clear it". A plain `string` cannot tell the two
apart; `validation.Sometimes[T]` can:

```go
type PatchPostRequest struct {
    Title    validation.Sometimes[string] `json:"title" form:"title"`
    Priority validation.Sometimes[int]    `json:"priority" form:"priority"`
}

func (r *PatchPostRequest) Rules() validation.Rules {
    return validation.Rules{
        // checked only when sent; Required then refuses "" and null
        validation.Field(&r.Title, rule.Required(), rule.Between(3, 120)),
        validation.Field(&r.Priority, rule.In(1, 2, 3)),
    }
}

if title, ok := req.Title.Get(); ok {
    post.Title = title
}
```

`Set` reports the field was sent and `Null` that it was sent as `null`
(or empty, in a form). A `Sometimes` field cannot carry a `validate`
tag, because a tag cannot tell a field left out from an empty one.
Validation panics on one and points you to typed rules.

## Form request lifecycle

A request type may implement any of these to take part in the lifecycle.
All are optional:

```go
type StorePostRequest struct {
    Title string `json:"title" validate:"required"`
    Slug  string `json:"slug"  validate:"required"`
    Kind  string `json:"kind"  validate:"required"`
}

// 1. Normalise the payload before the rules run.
func (r *StorePostRequest) PrepareForValidation(ctx *http.Context) error {
    if r.Slug == "" {
        r.Slug = support.Str.Slug(r.Title)
    }
    return nil
}

// 2. Decide whether the caller may make this request at all (403 when
//    false). Checked before validation, so an unauthorized request never
//    learns which fields exist.
func (r *StorePostRequest) Authorize(ctx *http.Context) bool {
    return auth.UserFrom(ctx) != nil
}

// 3. Rules that tags cannot express, because they depend on the payload.
//    They run against the prepared request, so the slug derived above is
//    checked rather than skipped.
func (r *StorePostRequest) Rules() map[string]string {
    if r.Kind == "company" {
        return map[string]string{"vat": "required"}
    }
    return nil
}

// 4. Message and attribute overrides, scoped to this request only.
func (r *StorePostRequest) Messages() map[string]string {
    return map[string]string{"title.required": "Give the post a title."}
}

func (r *StorePostRequest) Attributes() map[string]string {
    return map[string]string{"vat": "VAT number"}
}

// 5. Cross-field checks, run once the rules pass.
func (r *StorePostRequest) AfterValidation(ctx *http.Context) map[string][]string {
    if r.Slug == r.Title {
        return map[string][]string{"slug": {"The slug must differ from the title."}}
    }
    return nil
}
```

## Database rules

`unique` and `exists` query the database. They are wired automatically by
the `ValidationServiceProvider` when a connection is configured:

```go
type SignupRequest struct {
    Email  string `json:"email"  validate:"required,email,unique=users.email"`
    TeamID int64  `json:"team_id" validate:"required,exists=teams.id"`
}
```

Updates ignore the record's own row, Laravel's third argument:

```go
func (r *UpdateUserRequest) Rules() map[string]string {
    return map[string]string{
        "email": fmt.Sprintf("unique=users.email.%d", r.ID),   // ignores id = r.ID
        // "unique=users.email.7.team_id" names the column to ignore on
    }
}
```

Both rules **fail closed**: with no database available the check cannot be
answered, and passing would wave through the duplicate the rule exists to
stop. Table and column names must be plain identifiers.

`unique` doubles as go-playground's slice-distinctness rule; a param that
is not `table.column` keeps that meaning (`validate:"unique"`).

## Attributes that were not submitted

A rule describes a value, so an attribute the request did not carry has
nothing for `max`, `email` or `unique` to describe, and those rules are
skipped for it - as they are in Laravel. Rules about presence itself
(`required`, `required_if`, `prohibited`, ...) still apply, which is how
a missing field is caught:

```go
v.ValidateMap(map[string]any{}, map[string]string{
    "slug":  "max=140",          // skipped: no slug was submitted
    "email": "required,email",   // fails on required, not on email
})
```

Map validation checks one attribute at a time and has no view of its
siblings, so a conditional presence rule cannot read the field it names;
it fails closed rather than passing silently. Cross-field checks belong
in `AfterValidation`.

## Other Laravel rules

| Rule | Meaning |
| --- | --- |
| `confirmed` | must equal the `<Field>Confirmation` sibling |
| `date_format=2006-01-02` | a string date in that Go layout (a `time.Time` passes) |
| `after=2026-01-01T00:00:00Z` / `before=...` | a date strictly after/before that time |
| `prohibited` | must be absent or empty |
| `required_if=Kind company` | required when another field has a value |
| `required_unless=Kind individual` | required unless another field has a value |
| `required_with=Email` / `required_without=Email` | required alongside/without another field |

## Manual validation

```go
validator := validation.New()
result := validator.Validate(&input)
if result.Fails() {
    messages := result.Messages()   // map[string][]string
    first := result.First()
}

// Single values and maps
err := validator.ValidateValue(email, "required,email")
result = validator.ValidateMap(data, map[string]string{"name": "required"})
```

## Custom rules and messages

```go
validator.RegisterValidation("even", func(fl validator.FieldLevel) bool {
    return fl.Field().Int()%2 == 0
})

validator.SetMessages(map[string]string{
    "required": ":field is mandatory",
})
validator.SetAttributeNames(map[string]string{
    "email": "e-mail address",
})
```

Rules come from [go-playground/validator](https://github.com/go-playground/validator);
all of its tags (`uuid`, `url`, `oneof=`, `gtfield=`, ...) are available.
