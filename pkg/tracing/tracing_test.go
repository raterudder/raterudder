package tracing

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestProviderInit(t *testing.T) {
	t.Run("DisabledWhenSampleRateZero", func(t *testing.T) {
		p := &Provider{cfg: Config{SampleRate: 0}}
		err := p.Init(context.Background())
		require.NoError(t, err)
		assert.Nil(t, p.tp)
		require.NoError(t, p.Shutdown(context.Background()))
	})

	t.Run("DisabledWhenSampleRateNegative", func(t *testing.T) {
		p := &Provider{cfg: Config{SampleRate: -0.5}}
		err := p.Init(context.Background())
		require.NoError(t, err)
		assert.Nil(t, p.tp)
		require.NoError(t, p.Shutdown(context.Background()))
	})

	t.Run("ErrorsWhenProjectIDMissing", func(t *testing.T) {
		t.Setenv("GOOGLE_CLOUD_PROJECT", "")
		p := &Provider{cfg: Config{SampleRate: 1.0}}
		err := p.Init(context.Background())
		if !assert.Error(t, err) {
			return
		}
		assert.ErrorContains(t, err, "trace project ID is required")
	})
}

func TestNewTracerProvider(t *testing.T) {
	t.Run("SetsProjectIDAndServiceAttributes", func(t *testing.T) {
		t.Setenv("K_REVISION", "raterudder-staging-00682-abc")
		exp := tracetest.NewInMemoryExporter()
		tp, err := newTracerProvider(context.Background(), exp, "test-project", "raterudder-staging", 1.0)
		require.NoError(t, err)

		_, span := tp.Tracer("test").Start(context.Background(), "sampleSpan")
		span.End()
		require.NoError(t, tp.ForceFlush(context.Background()))

		spans := exp.GetSpans()
		require.NoError(t, tp.Shutdown(context.Background()))
		if assert.Len(t, spans, 1) {
			assert.Equal(t, "sampleSpan", spans[0].Name)
			attrs := spans[0].Resource.Attributes()
			assert.Contains(t, attrs, attribute.String("gcp.project_id", "test-project"))
			assert.Contains(t, attrs, attribute.String("service.name", "raterudder-staging"))
			assert.Contains(t, attrs, attribute.String("service.version", "raterudder-staging-00682-abc"))
		}
	})
}

func TestResolveProjectID(t *testing.T) {
	t.Run("PrefersExplicitFlag", func(t *testing.T) {
		t.Setenv("GOOGLE_CLOUD_PROJECT", "gcp-env")
		assert.Equal(t, "explicit-proj", resolveProjectID(context.Background(), "explicit-proj"))
	})

	t.Run("FallsBackToGoogleCloudProject", func(t *testing.T) {
		t.Setenv("GOOGLE_CLOUD_PROJECT", "gcp-env")
		assert.Equal(t, "gcp-env", resolveProjectID(context.Background(), ""))
	})
}

func TestResolveServiceName(t *testing.T) {
	t.Run("PrefersExplicitFlag", func(t *testing.T) {
		t.Setenv("K_SERVICE", "raterudder-staging")
		assert.Equal(t, "custom-svc", resolveServiceName("custom-svc"))
	})

	t.Run("FallsBackToKService", func(t *testing.T) {
		t.Setenv("K_SERVICE", "raterudder-staging")
		assert.Equal(t, "raterudder-staging", resolveServiceName(""))
	})

	t.Run("DefaultsToRaterudder", func(t *testing.T) {
		t.Setenv("K_SERVICE", "")
		assert.Equal(t, defaultServiceName, resolveServiceName(""))
	})
}

var _ sdktrace.SpanExporter = (*tracetest.InMemoryExporter)(nil)
