package telemetry

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	otlplogrus "go.opentelemetry.io/contrib/bridges/otellogrus"
	"go.opentelemetry.io/contrib/instrumentation/runtime"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/propagation"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

// ShutdownFunc flushes all providers and releases their resources.
// Safe to call exactly once; subsequent calls are no-ops.
type ShutdownFunc func(context.Context) error

// noop is the shutdown returned when telemetry is disabled.
var noop ShutdownFunc = func(context.Context) error { return nil }

// PrepareStartup resolves the collector before the bootstrap database opens.
// Starting the exporters waits until the stored preference is available.
func PrepareStartup(endpoint, version string) func(context.Context, bool) (ShutdownFunc, error) {
	endpoint = resolveEndpoint(endpoint)
	if endpoint == "" {
		sqlInstrumentationDisabled.Store(true)
	}
	return func(ctx context.Context, allowed bool) (ShutdownFunc, error) {
		if !allowed {
			return initResolved(ctx, "", version)
		}
		return initResolved(ctx, endpoint, version)
	}
}

func resolveEndpoint(endpoint string) string {
	if endpoint == "" {
		return os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT")
	}
	return endpoint
}

// Init wires up the OTel SDK against endpoint and registers the
// resulting providers as the OTel globals. version is folded into
// the resource as service.version (overridden if the operator sets
// OTEL_RESOURCE_ATTRIBUTES=service.version=...).
//
// endpoint may be:
//   - ""                            -> telemetry disabled, returns no-op.
//   - "http://host:4318"            -> OTLP/HTTP.
//   - "https://host:4318"           -> OTLP/HTTP over TLS.
//
// OTLP/gRPC is not supported: grpc://, grpcs:// and bare host:port
// endpoints, and OTEL_EXPORTER_OTLP_PROTOCOL=grpc, log a warning and
// export OTLP/HTTP instead (port 4317 becomes 4318).
//
// If endpoint is empty but OTEL_EXPORTER_OTLP_ENDPOINT is set,
// the env var wins and telemetry is enabled.
func Init(ctx context.Context, endpoint, version string) (ShutdownFunc, error) {
	return initResolved(ctx, resolveEndpoint(endpoint), version)
}

func initResolved(ctx context.Context, endpoint, version string) (ShutdownFunc, error) {
	if endpoint == "" {
		sqlInstrumentationDisabled.Store(true)
		return noop, nil
	}

	target, err := parseEndpoint(endpoint)
	if err != nil {
		return noop, fmt.Errorf("invalid --otel endpoint %q: %w", endpoint, err)
	}
	if target.fromGRPC {
		log.WithFields(log.Fields{"endpoint": endpoint, "using": target.String()}).
			Warn("OTLP/gRPC is not supported; exporting OTLP/HTTP instead")
	}
	if p := os.Getenv("OTEL_EXPORTER_OTLP_PROTOCOL"); strings.HasPrefix(p, "grpc") {
		log.WithField("OTEL_EXPORTER_OTLP_PROTOCOL", p).
			Warn("OTLP/gRPC is not supported; exporting OTLP/HTTP instead")
	}

	// buildResource may return a partial resource alongside an error
	// (e.g. one detector tripped). A partial resource is still usable;
	// log and proceed instead of disabling telemetry entirely.
	res, err := buildResource(ctx, version)
	if err != nil {
		log.WithError(err).Warn("OTel resource detection partial; continuing")
	}

	traceExp, err := newTraceExporter(ctx, target)
	if err != nil {
		return noop, fmt.Errorf("creating trace exporter: %w", err)
	}
	metricExp, err := newMetricExporter(ctx, target)
	if err != nil {
		// Best-effort cleanup of the trace exporter we already built.
		_ = traceExp.Shutdown(ctx)
		return noop, fmt.Errorf("creating metric exporter: %w", err)
	}
	logExp, err := newLogExporter(ctx, target)
	if err != nil {
		_ = traceExp.Shutdown(ctx)
		_ = metricExp.Shutdown(ctx)
		return noop, fmt.Errorf("creating log exporter: %w", err)
	}
	lp := sdklog.NewLoggerProvider(
		sdklog.WithProcessor(sdklog.NewBatchProcessor(logExp)),
		sdklog.WithResource(res),
	)

	// Trace provider: BatchSpanProcessor is the production default;
	// it batches spans before export to amortise the network cost.
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(traceExp),
		sdktrace.WithResource(res),
	)

	// Metric provider: PeriodicReader drives metric collection at a
	// fixed interval. The OTel default is 60s; ocman uses 30s so a
	// dashboard that pulls fresh metrics every minute always sees a
	// recent point. OTEL_METRIC_EXPORT_INTERVAL overrides this.
	mp := sdkmetric.NewMeterProvider(
		sdkmetric.WithReader(sdkmetric.NewPeriodicReader(metricExp,
			sdkmetric.WithInterval(30*time.Second),
		)),
		sdkmetric.WithResource(res),
	)

	otel.SetTracerProvider(tp)
	otel.SetMeterProvider(mp)
	// W3C trace context + baggage are the conventional defaults.
	// Ocman doesn't propagate baggage anywhere meaningful yet but
	// installing it here means future cross-process work just works.
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	))

	// Auto-collect Go runtime metrics (heap, goroutines, GC pauses).
	// Best-effort: a runtime-instrumentation failure shouldn't tank
	// the whole telemetry init.
	if err := runtime.Start(runtime.WithMeterProvider(mp), runtime.WithMinimumReadMemStatsInterval(15*time.Second)); err != nil {
		log.WithError(err).Warn("OTel runtime instrumentation failed to start")
	}

	// Export logrus records as OTel logs, correlated with the active span
	// when the entry carries a context. A hook preserves the existing
	// console output and logger's level filtering.
	log.AddHook(otlplogrus.NewHook("github.com/ocman/ocman",
		otlplogrus.WithLoggerProvider(lp),
	))

	log.WithFields(log.Fields{
		"endpoint": target.String(),
		"protocol": "http",
	}).Info("OTel telemetry initialised")

	shutdown := func(ctx context.Context) error {
		enabled.Store(false)
		var errs []error
		if err := lp.Shutdown(ctx); err != nil {
			errs = append(errs, fmt.Errorf("log provider shutdown: %w", err))
		}
		if err := tp.Shutdown(ctx); err != nil {
			errs = append(errs, fmt.Errorf("trace provider shutdown: %w", err))
		}
		if err := mp.Shutdown(ctx); err != nil {
			errs = append(errs, fmt.Errorf("metric provider shutdown: %w", err))
		}
		return errors.Join(errs...)
	}
	enabled.Store(true)
	sqlInstrumentationDisabled.Store(false)
	return shutdown, nil
}

// buildResource folds ocman's service identity into the OTel resource.
//
// We don't pin a schema URL on our local attribute set: that lets the
// resource keep whatever SchemaURL the SDK's Default() picked, which
// in turn moves with otel/sdk releases. Pinning it (e.g. to
// semconv/v1.26.0) would make Merge() error on every SDK upgrade with
// "conflicting Schema URL". The attribute keys we set
// (service.name, service.version) are stable across schema versions,
// so dropping the URL has no observable effect on the data.
//
// service.instance.id is a per-process UUID. Without it, two ocman
// processes pushing to the same OTLP endpoint (e.g. the Air-built dev
// binary and a separately-installed GUI build) collide on a single
// Prometheus series — the counters interleave, every push looks like
// a counter reset to rate(), and dashboards report rates orders of
// magnitude higher than reality. Setting it forces each process into
// its own series and the dashboards become accurate again.
//
// OTEL_SERVICE_NAME / OTEL_RESOURCE_ATTRIBUTES still win because
// resource.WithFromEnv runs last and Merge prefers the latter.
func buildResource(ctx context.Context, version string) (*resource.Resource, error) {
	if version == "" {
		version = "dev"
	}
	// Order matters: resource.New folds the option list left-to-right
	// and later detectors win on conflict. We want OTEL_SERVICE_NAME
	// / OTEL_RESOURCE_ATTRIBUTES to override our defaults, so the
	// env-detector runs last.
	res, err := resource.New(ctx,
		resource.WithAttributes(
			attribute.String("service.name", "ocman"),
			attribute.String("service.version", version),
			attribute.String("service.instance.id", uuid.NewString()),
		),
		resource.WithTelemetrySDK(),
		resource.WithProcessRuntimeName(),
		resource.WithProcessRuntimeVersion(),
		resource.WithProcessRuntimeDescription(),
		resource.WithHost(),
		resource.WithFromEnv(),
	)
	if err != nil {
		// resource.New returns a partial resource alongside the error
		// (e.g. when one detector fails). The partial value is still
		// usable; callers should log and proceed.
		return res, err
	}
	return res, nil
}
