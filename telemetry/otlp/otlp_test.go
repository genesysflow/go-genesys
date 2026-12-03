package otlp_test

import (
	"context"
	"testing"

	"github.com/genesysflow/go-genesys/telemetry/otlp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

func TestFromEnvIsOffWithoutAnEndpoint(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "")
	provider, err := otlp.FromEnv(nil)
	require.NoError(t, err)
	assert.Nil(t, provider)
}

func TestFromEnvIsOffWhenTheSDKIsDisabled(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://localhost:4318")
	t.Setenv("OTEL_SDK_DISABLED", "true")
	provider, err := otlp.FromEnv(nil)
	require.NoError(t, err)
	assert.Nil(t, provider)
}

func TestFromEnvBuildsAProviderForAnEndpoint(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://localhost:4318")
	t.Setenv("OTEL_SDK_DISABLED", "")
	t.Setenv("OTEL_SERVICE_NAME", "blog")
	provider, err := otlp.FromEnv(nil)
	require.NoError(t, err)
	sdk, ok := provider.(*sdktrace.TracerProvider)
	require.True(t, ok)
	require.NoError(t, sdk.Shutdown(context.Background()))
}
