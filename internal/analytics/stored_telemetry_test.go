package analytics

import (
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
)

func TestTelemetryStatsReadStatev2AfterNativeDatabaseCloses(t *testing.T) {
	f, h, _ := analyticsParityFixture(t)
	reader, release, reason := h.projection(t.Context())
	if reader == nil {
		t.Fatal(reason)
	}
	want, err := reader.GetStats(t.Context())
	release()
	if err != nil {
		t.Fatal(err)
	}
	if err := f.legacy.Close(); err != nil {
		t.Fatal(err)
	}
	f.refreshStats(t.Context())
	got := f.cachedStats()
	if got == nil || got.TotalSessions != want.TotalSessions || got.TotalTokensIn != want.TotalTokensIn {
		t.Fatalf("telemetry still read native DB: got=%+v want=%+v", got, want)
	}
	// An incomplete import never falls back to a native reader or clears the
	// last successfully measured statev2 snapshot.
	h.Instances = func() ([]string, bool) { return nil, false }
	f.refreshStats(t.Context())
	if f.cachedStats() != got {
		t.Fatal("unavailable import replaced last good metrics")
	}
}

func TestStoredLLMMetricsRetriesInitialImportAndKeepsCursorOnFailure(t *testing.T) {
	f, h, _ := analyticsParityFixture(t)
	reader, release, reason := h.projection(t.Context())
	if reader == nil {
		t.Fatal(reason)
	}
	want, err := reader.GetLLMMessageCursor(t.Context(), time.Now())
	release()
	if err != nil || want.Seen["one"] == 0 || want.Since == 0 {
		t.Fatalf("cursor: %+v %v", want, err)
	}
	_ = f.legacy.Close()
	instances := h.Instances
	h.Instances = func() ([]string, bool) { return nil, false }
	cursor, seeded := db.LLMMessageCursor{}, false
	f.runStoredLLMMetricsTick(t.Context(), nil, &cursor, &seeded)
	if seeded || cursor.Seen != nil {
		t.Fatal("unavailable initial import advanced cursor")
	}
	h.Instances = instances
	f.runStoredLLMMetricsTick(t.Context(), nil, &cursor, &seeded)
	if !seeded || cursor.Seen["one"] != want.Seen["one"] {
		t.Fatalf("recovered import did not seed cursor: %v %+v want %+v", seeded, cursor, want)
	}
	cursor = db.LLMMessageCursor{}
	f.runStoredLLMMetricsTick(t.Context(), nil, &cursor, &seeded)
	if cursor.Seen["one"] != want.Seen["one"] {
		t.Fatalf("statev2 scan failed: %+v want %+v", cursor, want)
	}
	h.Instances = func() ([]string, bool) { return nil, false }
	f.runStoredLLMMetricsTick(t.Context(), nil, &cursor, &seeded)
	if cursor.Seen["one"] != want.Seen["one"] {
		t.Fatal("unavailable import consumed telemetry cursor")
	}
	f.deps.HistoryAnalytics = nil
	if err := f.withStoredAnalytics(t.Context(), nil); err == nil {
		t.Fatal("missing history accepted")
	}
}
