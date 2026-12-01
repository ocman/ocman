package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/ocman/ocman/internal/state/statetest"
	"github.com/ocman/ocman/internal/telemetry"
)

func TestTelemetryStartupHonorsOptOut(t *testing.T) {
	for _, tc := range []struct{ name, flag, env string }{
		{"explicit endpoint", "tcp://invalid", ""},
		{"environment endpoint", "", "tcp://invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", tc.env)
			db := statetest.Open(t)
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte("version: 1\nsettings:\n  telemetry.export_allowed: false\n"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := db.EnableFileConfig(t.Context(), path); err != nil {
				t.Fatal(err)
			}
			diagnostics := telemetryStartup{start: telemetry.PrepareStartup(tc.flag, "test")}
			if err := diagnostics.init(t.Context(), db); err != nil {
				t.Fatalf("opt-out should skip exporter setup entirely: %v", err)
			}
			defer diagnostics.close()
			if telemetry.Enabled() {
				t.Fatal("export active despite stored opt-out")
			}
			if err := db.SetSetting(t.Context(), "telemetry.export_allowed", "true"); err != nil {
				t.Fatal(err)
			}
			if err := diagnostics.init(t.Context(), db); err != nil {
				t.Fatalf("in-process reload should not reinitialize telemetry: %v", err)
			}
			restarted := telemetryStartup{start: telemetry.PrepareStartup(tc.flag, "test")}
			defer restarted.close()
			if err := restarted.init(t.Context(), db); err == nil {
				t.Fatal("opt-in on restart should attempt to initialize the configured exporter")
			}
		})
	}
}

func TestTelemetryStartupFailsClosedOnInvalidPreference(t *testing.T) {
	db := statetest.Open(t)
	if err := db.SetSetting(t.Context(), "telemetry.export_allowed", "invalid"); err != nil {
		t.Fatal(err)
	}
	diagnostics := telemetryStartup{start: func(_ context.Context, allowed bool) (telemetry.ShutdownFunc, error) {
		if allowed {
			t.Fatal("invalid preference allowed export")
		}
		return func(context.Context) error { return nil }, nil
	}}
	defer diagnostics.close()
	if err := diagnostics.init(t.Context(), db); err != nil {
		t.Fatal(err)
	}
}
