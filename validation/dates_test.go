package validation_test

import (
	"testing"
	"time"

	"github.com/genesysflow/go-genesys/validation"
	"github.com/genesysflow/go-genesys/validation/rule"
	"github.com/go-playground/validator/v10"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type scheduleForm struct {
	DueOn     string     `json:"due_on"`
	Stamp     string     `json:"stamp"`
	StartsAt  time.Time  `json:"starts_at"`
	ExpiresAt *time.Time `json:"expires_at"`
	Reminder  string     `json:"reminder"`
}

var cutoff = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func (f *scheduleForm) Rules() validation.Rules {
	return validation.Rules{
		validation.Field(&f.DueOn, rule.Required(), rule.Date(time.DateOnly)),
		validation.Field(&f.Stamp, rule.Optional(), rule.Date(time.RFC1123)),
		validation.Field(&f.StartsAt, rule.Date(time.DateOnly), rule.After(cutoff)),
		validation.Field(&f.ExpiresAt, rule.Optional(), rule.Before(cutoff)),
		validation.Field(&f.Reminder, rule.Optional(), rule.After(cutoff)),
	}
}

// rule.Date is the typed date rule that used to need
// rule.Custom("datetime", "2006-01-02") - which panics on a time.Time.
func TestTypedDateRules(t *testing.T) {
	v := validation.New()
	before, after := cutoff.Add(-time.Hour), cutoff.Add(time.Hour)

	valid := &scheduleForm{
		DueOn: "2026-03-01", Stamp: "Mon, 02 Jan 2006 15:04:05 MST",
		StartsAt: after, ExpiresAt: &before, Reminder: "2026-02-01",
	}
	result := v.ValidateRules(valid, valid.Rules())
	require.True(t, result.Passes(), result.Messages())

	invalid := &scheduleForm{
		DueOn: "03/01/2026", Stamp: "2006-01-02",
		StartsAt: before, ExpiresAt: &after, Reminder: "2025-12-31",
	}
	result = v.ValidateRules(invalid, invalid.Rules())
	assert.Equal(t, map[string][]string{
		"due_on":     {"Due On must be a date in the format 2006-01-02"},
		"stamp":      {"Stamp must be a date in the format Mon, 02 Jan 2006 15:04:05 MST"},
		"starts_at":  {"Starts At must be a date after 2026-01-01T00:00:00Z"},
		"expires_at": {"Expires At must be a date before 2026-01-01T00:00:00Z"},
		"reminder":   {"Reminder must be a date after 2026-01-01T00:00:00Z"},
	}, result.Messages())
}

// The same rules as tags.
func TestDateRuleTags(t *testing.T) {
	type form struct {
		DueOn string    `json:"due_on" validate:"date_format=2006-01-02"`
		At    time.Time `json:"at" validate:"after=2026-01-01T00:00:00Z"`
	}
	v := validation.New()
	assert.True(t, v.Validate(&form{DueOn: "2026-02-03", At: cutoff.Add(time.Second)}).Passes())
	assert.Equal(t, map[string][]string{
		"due_on": {"Due On must be a date in the format 2006-01-02"},
		"at":     {"At must be a date after 2026-01-01T00:00:00Z"},
	}, v.Validate(&form{DueOn: "tomorrow", At: cutoff}).Messages())
}

func TestCheckTagFindsAnUnknownRuleWithoutRunningAny(t *testing.T) {
	v := validation.New()
	ran := false
	require.NoError(t, v.RegisterValidation("slug", func(validator.FieldLevel) bool { ran = true; return true }))

	for _, tag := range []string{"required,email", "omitempty,min=3|eq=0", "dive,required", "unique=users.email", "slug", "date_format=2006-01-02", "-"} {
		assert.NoError(t, v.CheckTag(tag), tag)
	}
	assert.False(t, ran)

	var unknown *validation.UnknownRuleError
	require.ErrorAs(t, v.CheckTag("requird,email"), &unknown)
	assert.Equal(t, "requird", unknown.Name)
	require.ErrorAs(t, v.CheckTag("required,datetme=2006-01-02"), &unknown)
	assert.Equal(t, "datetme", unknown.Name)
}
