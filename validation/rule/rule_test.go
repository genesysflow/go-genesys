package rule_test

import (
	"strings"
	"testing"

	"github.com/genesysflow/go-genesys/validation/rule"
	"github.com/stretchr/testify/assert"
)

func tags(r rule.Rule) string {
	var out []string
	for _, check := range r.Checks() {
		out = append(out, check.Tag())
	}
	return strings.Join(out, ",")
}

type table string

func (t table) TableName() string { return string(t) }

func TestRulesAreTheValidatorsTags(t *testing.T) {
	for want, r := range map[string]rule.Rule{
		"required":                          rule.Required(),
		"omitempty":                         rule.Optional(),
		"min=3":                             rule.Min(3),
		"max=1.5":                           rule.Max(1.5),
		"min=3,max=120":                     rule.Between(3, 120),
		"len=6":                             rule.Size(6),
		"gt=0":                              rule.GreaterThan(0),
		"gte=18":                            rule.AtLeast(18),
		"lt=10":                             rule.LessThan(10),
		"lte=10":                            rule.AtMost(10),
		"email":                             rule.Email(),
		"oneof=draft published":             rule.In("draft", "published"),
		"oneof=1 2":                         rule.In(1, 2),
		"oneof='in review' '' a0x2Cb":       rule.In("in review", "", "a,b"),
		"unique=posts.slug":                 rule.Unique(table("posts"), "slug"),
		"exists=users.id":                   rule.Exists(table("users"), "id"),
		"unique=posts.slug.hex:612e2c7c.id": rule.Unique(table("posts"), "slug").Ignore("a.,|"),
		"unique=posts.slug.hex:3432.slug":   rule.Unique(table("posts"), "slug").Ignore(42, "slug"),
		"starts_with=a0x7Cb":                rule.Custom("starts_with", "a|b"),
	} {
		assert.Equal(t, want, tags(r))
	}
}

func TestMessagesTravelWithTheirChecks(t *testing.T) {
	for _, check := range rule.Between(3, 120).Message("3 to 120, please").Checks() {
		assert.Equal(t, "3 to 120, please", check.Message, check.Name)
	}
	assert.Equal(t, "taken", rule.Unique(table("posts"), "slug").Message("taken").Checks()[0].Message)
	assert.Empty(t, rule.Required().Checks()[0].Message, "Message returns a copy")
}

func TestRulesRefuseWhatCannotBeExpressed(t *testing.T) {
	assert.Panics(t, func() { rule.In[string]() })
	assert.Panics(t, func() { rule.In("it's") })
	assert.Panics(t, func() { rule.Unique(table("posts; drop"), "slug") })
	assert.Panics(t, func() { rule.Unique(table("posts"), "slug").Ignore(1, "id = 1 or 1") })
	assert.Panics(t, func() { rule.Custom("max=3") })
}
