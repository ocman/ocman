package telemetry

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// withTestMeterProvider installs a fresh SDK MeterProvider with a
// ManualReader as the global, resets the cache-instrument once-state
// so the gauge binds to it, and returns the reader for
// collecting. The previous global is restored on cleanup.
func withTestMeterProvider(t *testing.T) *sdkmetric.ManualReader {
	t.Helper()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	prev := otel.GetMeterProvider()
	otel.SetMeterProvider(provider)

	resetCacheInstrumentsForTests()

	t.Cleanup(func() {
		otel.SetMeterProvider(prev)
		resetCacheInstrumentsForTests()
		_ = provider.Shutdown(context.Background())
	})
	return reader
}

// collectMetrics drains the manual reader and returns the captured
// metrics keyed by name for ergonomic assertions.
func collectMetrics(t *testing.T, reader *sdkmetric.ManualReader) map[string]metricdata.Metrics {
	t.Helper()

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	out := map[string]metricdata.Metrics{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			out[m.Name] = m
		}
	}
	return out
}

func TestCacheMetrics_EmptyNameIsNoOp(t *testing.T) {
	reader := withTestMeterProvider(t)
	m := NewCacheMetrics("")
	ctx := context.Background()

	m.RecordHit(ctx)
	m.RecordMiss(ctx)
	m.RecordEvictions(ctx, 10)

	metrics := collectMetrics(t, reader)
	// No instruments created -> the SDK collects zero scope metrics
	// for our scope. Lookups/evictions metrics may exist (instruments
	// are created lazily on first non-empty-name call from another
	// test) but should have zero data points for this run.
	if lookups, ok := metrics["ocman.cache.lookups"]; ok {
		if sum, ok := lookups.Data.(metricdata.Sum[int64]); ok && len(sum.DataPoints) > 0 {
			t.Errorf("expected no lookup data points, got %v", sum.DataPoints)
		}
	}
}

func TestRegisterCacheSizeGauge_IgnoresEmptyName(t *testing.T) {
	withTestMeterProvider(t)

	// Should not panic, should not register anything.
	RegisterCacheSizeGauge("", func() int64 { return 1 })
	RegisterCacheSizeGauge("name", nil)

	cacheSizesMu.RLock()
	n := len(cacheSizes)
	cacheSizesMu.RUnlock()
	if n != 0 {
		t.Errorf("expected 0 registered sizers, got %d", n)
	}
}
