package app

import (
	"context"
	"errors"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/startup"
	"github.com/ocman/ocman/internal/state/statetest"
	"github.com/ocman/ocman/internal/telemetry"
	"github.com/ocman/ocman/internal/testutil"
)

func TestTelemetryStartupHonorsOptOut(t *testing.T) {
	for _, tc := range []struct{ name, flag, env string }{
		{"explicit endpoint", "tcp://invalid", ""},
		{"environment endpoint", "", "tcp://invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", tc.env)
			db := statetest.Open(t)
			if err := db.SetSetting(t.Context(), "telemetry.export_allowed", "false"); err != nil {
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

func TestHeadlessInvalidTelemetryExitsNonzero(t *testing.T) {
	if os.Getenv("OCMAN_TEST_INVALID_OTEL") == "1" {
		flag.CommandLine = flag.NewFlagSet("ocman", flag.ExitOnError)
		os.Args = []string{"ocman", "-gui=false", "-addr=127.0.0.1:0", "-mcp-addr=", "-log-file=off", "-otel=tcp://invalid"}
		Run("test", skillCatalog)
		return
	}
	root := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestHeadlessInvalidTelemetryExitsNonzero$")
	cmd.Env = testutil.IsolatedEnv("OCMAN_TEST_INVALID_OTEL=1", "HOME="+root, "XDG_CONFIG_HOME="+root,
		"XDG_DATA_HOME="+root, "OCMAN_CONFIG="+filepath.Join(root, "config.yaml"), "OCMAN_STATE_DB="+filepath.Join(root, "state.db"),
		"OCMAN_AUTH_PASSWORD=", "OCMAN_PUBLIC_BASE_URL=", "OCMAN_RELAY_URL=", "WAILS_BINDINGS=")
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("headless process did not exit after invalid endpoint: %s", out)
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 || !strings.Contains(string(out), "invalid --otel endpoint") {
		t.Fatalf("expected exit 1 for invalid endpoint; got %v:\n%s", err, out)
	}
}

func TestTelemetryStartupErrorKeepsGUIDiagnostics(t *testing.T) {
	cause := errors.New("test exporter failure")
	var fatal *startup.ExitError
	if got := telemetryStartupError(cause, true); !errors.Is(got, cause) || errors.As(got, &fatal) {
		t.Fatalf("GUI error should retain diagnostics: %v", got)
	}
	err := telemetryStartupError(cause, false)
	if !errors.As(err, &fatal) || !errors.Is(err, cause) {
		t.Fatalf("headless error should exit and preserve cause: %v", err)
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
