package tracing

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"cloud.google.com/go/compute/metadata"
	"github.com/levenlabs/go-lflag"
	"github.com/raterudder/raterudder/pkg/log"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.34.0"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/oauth"
)

const (
	defaultEndpoint    = "telemetry.googleapis.com:443"
	defaultServiceName = "raterudder"
	cloudPlatformScope = "https://www.googleapis.com/auth/cloud-platform"
	initTimeout        = 5 * time.Second
)

// Config holds configuration for OpenTelemetry tracing export.
type Config struct {
	SampleRate  float64
	ProjectID   string
	Endpoint    string
	ServiceName string
}

// Provider manages the lifecycle of the global OpenTelemetry TracerProvider.
type Provider struct {
	cfg Config
	tp  *sdktrace.TracerProvider
}

// Configured registers CLI/environment flags for Cloud Trace and initializes the global
// TracerProvider during lflag.Configure when trace-sample-rate > 0.
func Configured() *Provider {
	sampleRateStr := lflag.String("trace-sample-rate", "-1", "OpenTelemetry trace sample rate: 0 disables tracing, -1 follows parent sampling only (default), (0,1] samples that fraction even when parent is unsampled")
	projectID := lflag.String("trace-project-id", "", "Google Cloud Project ID for Cloud Trace (defaults to GOOGLE_CLOUD_PROJECT or metadata)")
	endpoint := lflag.String("trace-endpoint", defaultEndpoint, "OTLP gRPC endpoint for exporting traces")
	serviceName := lflag.String("trace-service-name", "", "Service name reported in traces (defaults to K_SERVICE or raterudder)")

	p := &Provider{}

	lflag.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), initTimeout)
		defer cancel()

		sampleRate := -1.0
		rawRate := strings.TrimSpace(*sampleRateStr)
		if rawRate != "" {
			parsed, err := strconv.ParseFloat(rawRate, 64)
			if err != nil {
				log.Ctx(ctx).ErrorContext(ctx, "invalid trace-sample-rate; continuing without trace export", slog.String("value", rawRate), slog.Any("error", err))
				return
			}
			sampleRate = parsed
		}

		p.cfg = Config{
			SampleRate:  sampleRate,
			ProjectID:   *projectID,
			Endpoint:    *endpoint,
			ServiceName: *serviceName,
		}
		if err := p.Init(ctx); err != nil {
			log.Ctx(ctx).ErrorContext(ctx, "failed to initialize tracing; continuing without trace export", slog.Any("error", err))
		}
	})

	return p
}

// Init configures and registers the global OpenTelemetry TracerProvider and propagator.
// SampleRate == 0 disables tracing. SampleRate == -1 enables parent-based sampling only
// (no-op when no GCP project ID is available, e.g., local dev). SampleRate in (0, 1]
// samples that fraction even when a remote parent (such as Cloud Run) is unsampled.
func (p *Provider) Init(ctx context.Context) error {
	if p.cfg.SampleRate == 0 || p.cfg.SampleRate < -1 {
		return nil
	}

	sampleRate := min(p.cfg.SampleRate, 1.0)
	projectID := resolveProjectID(ctx, p.cfg.ProjectID)
	if projectID == "" {
		if sampleRate < 0 {
			// Default parent-only mode stays a quiet no-op outside GCP (e.g. local dev/tests).
			return nil
		}
		return fmt.Errorf("trace project ID is required when tracing is enabled")
	}

	serviceName := resolveServiceName(p.cfg.ServiceName)
	endpoint := p.cfg.Endpoint
	if endpoint == "" {
		endpoint = defaultEndpoint
	}

	creds, err := oauth.NewApplicationDefault(ctx, cloudPlatformScope)
	if err != nil {
		return fmt.Errorf("failed to create Google ADC credentials for tracing: %w", err)
	}

	exporter, err := otlptracegrpc.New(ctx,
		otlptracegrpc.WithEndpoint(endpoint),
		otlptracegrpc.WithDialOption(grpc.WithPerRPCCredentials(creds)),
	)
	if err != nil {
		return fmt.Errorf("failed to create OTLP trace exporter: %w", err)
	}

	tp, err := newTracerProvider(ctx, exporter, projectID, serviceName, sampleRate)
	if err != nil {
		_ = exporter.Shutdown(ctx)
		return err
	}

	p.tp = tp
	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	))

	log.Ctx(ctx).InfoContext(ctx, "tracing initialized",
		slog.String("projectID", projectID),
		slog.String("serviceName", serviceName),
		slog.String("endpoint", endpoint),
		slog.Float64("sampleRate", sampleRate),
	)
	return nil
}

// Shutdown flushes and shuts down the TracerProvider if tracing was enabled.
func (p *Provider) Shutdown(ctx context.Context) error {
	if p.tp == nil {
		return nil
	}
	return p.tp.Shutdown(ctx)
}

func newTracerProvider(
	ctx context.Context,
	exporter sdktrace.SpanExporter,
	projectID string,
	serviceName string,
	sampleRate float64,
) (*sdktrace.TracerProvider, error) {
	attrs := []attribute.KeyValue{
		semconv.ServiceName(serviceName),
		attribute.String("gcp.project_id", projectID),
	}
	if rev := os.Getenv("K_REVISION"); rev != "" {
		attrs = append(attrs, semconv.ServiceVersion(rev))
	}

	res, err := resource.New(ctx,
		resource.WithAttributes(attrs...),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create tracing resource: %w", err)
	}

	var sampler sdktrace.Sampler
	if sampleRate < 0 {
		// Parent-only mode (-1): follow the upstream Cloud Run / caller sampling decision.
		sampler = sdktrace.ParentBased(sdktrace.NeverSample())
	} else {
		// Cloud Run injects a remote traceparent with sampled=0 on most requests.
		// Override RemoteParentNotSampled so an explicit trace-sample-rate still takes effect
		// while preserving the upstream trace ID for log correlation.
		ratioSampler := sdktrace.TraceIDRatioBased(sampleRate)
		sampler = sdktrace.ParentBased(
			ratioSampler,
			sdktrace.WithRemoteParentNotSampled(ratioSampler),
		)
	}

	return sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exporter),
		sdktrace.WithResource(res),
		sdktrace.WithSampler(sampler),
	), nil
}

func resolveProjectID(ctx context.Context, explicit string) string {
	if explicit != "" {
		return explicit
	}
	if v := os.Getenv("GOOGLE_CLOUD_PROJECT"); v != "" {
		return v
	}
	if metadata.OnGCE() {
		if id, err := metadata.ProjectIDWithContext(ctx); err == nil && id != "" {
			return id
		}
	}
	return ""
}

func resolveServiceName(explicit string) string {
	if explicit != "" {
		return explicit
	}
	if v := os.Getenv("K_SERVICE"); v != "" {
		return v
	}
	return defaultServiceName
}
