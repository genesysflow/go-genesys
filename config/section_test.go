package config_test

import (
	"testing"
	"time"

	"github.com/genesysflow/go-genesys/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type mailSettings struct {
	FromAddress string `config:"from_address,required"`
	Retries     int
}

type appSettings struct {
	Name        string `config:"name,required"`
	URL         string `default:"http://localhost:3000"`
	Debug       bool
	Port        int
	Ratio       float64
	Grace       time.Duration `default:"30s"`
	Timeout     time.Duration
	Hosts       []string
	Labels      map[string]string
	Region      string `env:"SECTION_TEST_REGION" default:"eu"`
	MaxIdleConn int
	Mail        mailSettings
	Ignored     string `config:"-"`
}

func loaded(data map[string]any) *config.Config {
	cfg := config.New()
	cfg.Merge(data)
	return cfg
}

func TestSectionReadsTypedFieldsFromStrings(t *testing.T) {
	// Values interpolated from the environment arrive as strings.
	cfg := loaded(map[string]any{"app": map[string]any{
		"name":          "Blog",
		"debug":         "true",
		"port":          "8080",
		"ratio":         "0.5",
		"timeout":       "90",
		"hosts":         "a.test, b.test",
		"labels":        map[string]any{"team": "core", "tier": 1},
		"max_idle_conn": 3000.0,
		"mail":          map[string]any{"from_address": "hi@blog.test", "retries": 3},
		"ignored":       "nope",
	}})

	settings, err := config.Section[appSettings](cfg, "app")
	require.NoError(t, err)
	assert.Equal(t, "Blog", settings.Name)
	assert.Equal(t, "http://localhost:3000", settings.URL, "the default fills a missing key")
	assert.True(t, settings.Debug)
	assert.Equal(t, 8080, settings.Port)
	assert.Equal(t, 0.5, settings.Ratio)
	assert.Equal(t, 30*time.Second, settings.Grace)
	assert.Equal(t, 90*time.Second, settings.Timeout, "a bare number is seconds")
	assert.Equal(t, []string{"a.test", "b.test"}, settings.Hosts)
	assert.Equal(t, map[string]string{"team": "core", "tier": "1"}, settings.Labels)
	assert.Equal(t, 3000, settings.MaxIdleConn, "MaxIdleConn reads max_idle_conn")
	assert.Equal(t, "hi@blog.test", settings.Mail.FromAddress)
	assert.Equal(t, 3, settings.Mail.Retries)
	assert.Empty(t, settings.Ignored)
	assert.Equal(t, "eu", settings.Region)
}

func TestSectionFallsBackToTheEnvironment(t *testing.T) {
	t.Setenv("SECTION_TEST_REGION", "us")
	cfg := loaded(map[string]any{"app": map[string]any{"name": "Blog", "mail": map[string]any{"from_address": "x@y"}}})

	settings, err := config.Section[appSettings](cfg, "app")
	require.NoError(t, err)
	assert.Equal(t, "us", settings.Region, "the env variable comes before the default")

	cfg.Set("app.region", "ap")
	settings, err = config.Section[appSettings](cfg, "app")
	require.NoError(t, err)
	assert.Equal(t, "ap", settings.Region, "configuration that says something wins")
}

func TestSectionReportsEveryProblemAtOnce(t *testing.T) {
	cfg := loaded(map[string]any{"app": map[string]any{
		"name":  "  ",
		"debug": "yes please",
		"port":  "eighty",
		"grace": "5 minutes",
	}})

	_, err := config.Section[appSettings](cfg, "app")
	require.Error(t, err)
	var sectionErr *config.SectionError
	require.ErrorAs(t, err, &sectionErr)
	assert.ElementsMatch(t, []string{
		"app.name: is required",
		`app.debug: "yes please" is not a boolean`,
		`app.port: "eighty" is not a whole number that fits int`,
		`app.grace: "5 minutes" is not a duration (30s, 5m, or a number of seconds)`,
		"app.mail.from_address: is required",
	}, sectionErr.Problems)
	assert.Contains(t, err.Error(), `config: "app" does not fit config_test.appSettings`)
}

func TestSectionRefusesANonStruct(t *testing.T) {
	_, err := config.Section[string](config.New(), "app")
	assert.Error(t, err)
	assert.Panics(t, func() { config.MustSection[appSettings](config.New(), "app") })
}

func TestSectionRefusesAScalarWhereASectionBelongs(t *testing.T) {
	cfg := loaded(map[string]any{"app": map[string]any{"name": "Blog", "mail": "off"}})
	_, err := config.Section[appSettings](cfg, "app")
	require.Error(t, err)
	assert.Contains(t, err.Error(), `app.mail: "off" is not a section of settings`)
}

func TestSectionRefusesADurationTooLongToHold(t *testing.T) {
	type timing struct {
		Grace time.Duration
	}
	for _, raw := range []any{"10000000000", int64(10000000000), 1e10} {
		cfg := loaded(map[string]any{"app": map[string]any{"grace": raw}})
		_, err := config.Section[timing](cfg, "app")
		require.Error(t, err, raw)
		assert.Contains(t, err.Error(), "longer than a duration can hold")
	}

	cfg := loaded(map[string]any{"app": map[string]any{"grace": "1.5"}})
	settings, err := config.Section[timing](cfg, "app")
	require.NoError(t, err)
	assert.Equal(t, 1500*time.Millisecond, settings.Grace)
}

func TestSectionRequiresARequiredNestedSection(t *testing.T) {
	type smtp struct {
		Host string `default:"localhost"`
	}
	type settings struct {
		SMTP smtp `config:"smtp,required"`
	}

	for name, app := range map[string]map[string]any{
		"absent": {},
		"empty":  {"smtp": map[string]any{}},
	} {
		_, err := config.Section[settings](loaded(map[string]any{"app": app}), "app")
		require.Error(t, err, name)
		assert.Contains(t, err.Error(), "app.smtp: is required", name)
	}

	cfg := loaded(map[string]any{"app": map[string]any{"smtp": map[string]any{"port": 25}}})
	got, err := config.Section[settings](cfg, "app")
	require.NoError(t, err)
	assert.Equal(t, "localhost", got.SMTP.Host)
}

func TestSectionReadsListsOfANamedStringType(t *testing.T) {
	type region string
	type settings struct {
		Regions []region
	}
	for _, raw := range []any{"eu, us", []any{"eu", "us"}} {
		got, err := config.Section[settings](loaded(map[string]any{"app": map[string]any{"regions": raw}}), "app")
		require.NoError(t, err)
		assert.Equal(t, []region{"eu", "us"}, got.Regions)
	}
}
