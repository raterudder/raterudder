package tracing

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

func TestProviderInit(t *testing.T) {
	t.Run("DisabledWhenSampleRateZero", func(t *testing.T) {
		p := &Provider{cfg: Config{SampleRate: 0}}
		err := p.Init(context.Background())
		require.NoError(t, err)
		assert.Nil(t, p.tp)
		require.NoError(t, p.Shutdown(context.Background()))
	})

	t.Run("NoOpInParentOnlyModeWhenProjectIDMissing", func(t *testing.T) {
		t.Setenv("GOOGLE_CLOUD_PROJECT", "")
		p := &Provider{cfg: Config{SampleRate: -1}}
		err := p.Init(context.Background())
		require.NoError(t, err)
		assert.Nil(t, p.tp)
		require.NoError(t, p.Shutdown(context.Background()))
	})

	t.Run("DisabledWhenSampleRateBelowMinusOne", func(t *testing.T) {
		p := &Provider{cfg: Config{SampleRate: -2}}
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

	t.Run("SamplesRemoteUnsampledParentWhenSampleRateIsOne", func(t *testing.T) {
		exp := tracetest.NewInMemoryExporter()
		tp, err := newTracerProvider(context.Background(), exp, "test-project", "raterudder-staging", 1.0)
		require.NoError(t, err)

		// Cloud Run injects a remote traceparent with TraceFlags=0 (not sampled) on most requests.
		traceID, err := trace.TraceIDFromHex("25cc9b4078246fff42540df226b8e373")
		require.NoError(t, err)
		spanID, err := trace.SpanIDFromHex("00f067aa0ba902b7")
		require.NoError(t, err)
		remoteUnsampled := trace.NewSpanContext(trace.SpanContextConfig{
			TraceID: traceID,
			SpanID:  spanID,
			Remote:  true,
		})
		parentCtx := trace.ContextWithRemoteSpanContext(context.Background(), remoteUnsampled)

		_, span := tp.Tracer("test").Start(parentCtx, "remoteUnsampledChild")
		assert.True(t, span.SpanContext().IsSampled())
		assert.Equal(t, traceID, span.SpanContext().TraceID())
		span.End()
		require.NoError(t, tp.ForceFlush(context.Background()))

		spans := exp.GetSpans()
		require.NoError(t, tp.Shutdown(context.Background()))
		assert.Len(t, spans, 1)
	})

	t.Run("ParentOnlyModeFollowsRemoteParentSampling", func(t *testing.T) {
		exp := tracetest.NewInMemoryExporter()
		tp, err := newTracerProvider(context.Background(), exp, "test-project", "raterudder", -1)
		require.NoError(t, err)

		traceID, err := trace.TraceIDFromHex("25cc9b4078246fff42540df226b8e373")
		require.NoError(t, err)
		spanID, err := trace.SpanIDFromHex("00f067aa0ba902b7")
		require.NoError(t, err)

		// Unsampled remote parent -> not sampled
		unsampledCtx := trace.ContextWithRemoteSpanContext(context.Background(), trace.NewSpanContext(trace.SpanContextConfig{
			TraceID: traceID,
			SpanID:  spanID,
			Remote:  true,
		}))
		_, s1 := tp.Tracer("test").Start(unsampledCtx, "unsampledChild")
		assert.False(t, s1.SpanContext().IsSampled())
		s1.End()

		// Sampled remote parent -> sampled
		sampledCtx := trace.ContextWithRemoteSpanContext(context.Background(), trace.NewSpanContext(trace.SpanContextConfig{
			TraceID:    traceID,
			SpanID:     spanID,
			TraceFlags: trace.FlagsSampled,
			Remote:     true,
		}))
		_, s2 := tp.Tracer("test").Start(sampledCtx, "sampledChild")
		assert.True(t, s2.SpanContext().IsSampled())
		s2.End()

		require.NoError(t, tp.ForceFlush(context.Background()))
		spans := exp.GetSpans()
		require.NoError(t, tp.Shutdown(context.Background()))
		if assert.Len(t, spans, 1) {
			assert.Equal(t, "sampledChild", spans[0].Name)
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
