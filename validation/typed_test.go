package validation_test

import (
	"database/sql"
	"testing"

	"github.com/genesysflow/go-genesys/query"
	"github.com/genesysflow/go-genesys/validation"
	"github.com/genesysflow/go-genesys/validation/rule"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type Audit struct {
	Note string `json:"note"`
}

type profileForm struct {
	// First, so it shares the struct's address: matched by type too.
	Name   string `json:"name"`
	Email  string `form:"email_address"`
	Age    int
	Status string `json:"-" form:"state"`
	Audit
}

func (f *profileForm) Rules() validation.Rules {
	return validation.Rules{
		validation.Field(&f.Name, rule.Required(), rule.Between(2, 20)),
		validation.Field(&f.Email, rule.Required().Message("We need an :attribute."), rule.Email()).As("email"),
		validation.Field(&f.Age, rule.AtLeast(18)),
		validation.Field(&f.Status, rule.In("draft", "live")),
		validation.Field(&f.Note, rule.Max(5)),
	}
}

func TestTypedRulesNameFieldsAsTheClientSendsThem(t *testing.T) {
	form := &profileForm{Name: "A", Email: "", Age: 12, Status: "gone", Audit: Audit{Note: "too long"}}

	result := validation.New().ValidateRules(form, form.Rules())
	require.True(t, result.Fails())

	messages := result.Messages()
	assert.ElementsMatch(t, []string{"name", "email_address", "Age", "state", "note"}, keys(messages))
	assert.Equal(t, []string{"We need an email."}, messages["email_address"])
}

func TestTypedRulesPass(t *testing.T) {
	form := &profileForm{Name: "Ada", Email: "ada@example.com", Age: 36, Status: "live", Audit: Audit{Note: "ok"}}
	result := validation.New().ValidateRules(form, form.Rules())
	assert.True(t, result.Passes(), result.All())
}

type valueReceiverForm struct {
	Name string `json:"name"`
}

func (f valueReceiverForm) Rules() validation.Rules {
	return validation.Rules{validation.Field(&f.Name, rule.Required())}
}

// On a value receiver &f.Name points into a copy, not the request being
// validated: refused, saying how to fix it.
func TestTypedRulesRefuseAValueReceiver(t *testing.T) {
	form := &valueReceiverForm{}
	defer func() {
		recovered := recover()
		require.NotNil(t, recovered)
		assert.Contains(t, recovered, "pointer receiver")
	}()
	validation.New().ValidateRules(form, form.Rules())
}

func TestTypedUniqueIgnoresAValueHoldingSeparators(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.Exec(`CREATE TABLE users (id INTEGER PRIMARY KEY, email TEXT)`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO users (id, email) VALUES (3, 'a.b,c|d@example.com')`)
	require.NoError(t, err)

	v := validation.New()
	v.SetDatabaseResolver(func() (string, query.Executor, error) { return "sqlite", db, nil })

	type form struct {
		Email string `json:"email"`
	}
	f := &form{Email: "a.b,c|d@example.com"}
	rules := func(r rule.Database) validation.Rules {
		return validation.Rules{validation.Field(&f.Email, r)}
	}
	unique := rule.Unique(table("users"), "email")

	assert.True(t, v.ValidateRules(f, rules(unique)).Fails(), "the address is taken")

	// The ignored value holds a dot, a comma and a pipe - the separators
	// a rule string is split on - and still names the row.
	assert.True(t, v.ValidateRules(f, rules(unique.Ignore("a.b,c|d@example.com", "email"))).Passes())
	assert.True(t, v.ValidateRules(f, rules(unique.Ignore(3))).Passes())
	assert.True(t, v.ValidateRules(f, rules(unique.Ignore(4))).Fails())
}

type table string

func (t table) TableName() string { return string(t) }

func keys(m map[string][]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

type priorityForm struct {
	Priority int `json:"priority"`
}

// The field is checked as the int it is. Round-tripped through JSON it
// would be a float64, on which the validator's oneof panics.
func TestTypedRulesCheckTheFieldsGoValue(t *testing.T) {
	form := &priorityForm{Priority: 2}
	rules := validation.Rules{validation.Field(&form.Priority, rule.In(1, 2))}
	assert.True(t, validation.New().ValidateRules(form, rules).Passes())

	form.Priority = 3
	result := validation.New().ValidateRules(form, rules)
	require.True(t, result.Fails())
	assert.NotEmpty(t, result.FirstFor("priority"))
}
