package antigravity

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/testutil"
)

func fakeConnectionTools(t *testing.T, cli, version string, versionErr error, tmux bool) {
	t.Helper()
	agy := filepath.Join(t.TempDir(), "resolved-agy")
	previousLookup, previousOutput := lookPath, readVersionOutput
	t.Cleanup(func() { lookPath, readVersionOutput = previousLookup, previousOutput })
	lookPath = func(name string) (string, error) {
		switch {
		case name == cli:
			return agy, nil
		case name == "tmux" && tmux:
			return "/usr/bin/tmux", nil
		}
		return "", exec.ErrNotFound
	}
	readVersionOutput = func(_ context.Context, path string) ([]byte, error) {
		if path != agy {
			t.Fatalf("version probe used %q, want %q", path, agy)
		}
		return []byte(version), versionErr
	}
}

func TestConnectionInspectionReportsOnlyLocalPrerequisites(t *testing.T) {
	fakeConnectionTools(t, "agy", "  1.5.25\nignored\n", nil, true)
	got, err := InspectConfiguration(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !got.Ready || got.NativeVersion != "1.5.25" || got.IsolationSupported || got.AccountLabel != "" || got.Message == "" {
		t.Fatalf("inspection = %+v", got)
	}
	if len(got.Prerequisites) != 2 || !got.Prerequisites[0].OK || got.Prerequisites[0].Detail != "agy 1.5.25" || !got.Prerequisites[1].OK {
		t.Fatalf("prerequisites = %+v", got.Prerequisites)
	}
}

func TestConnectionInspectionReportsMissingPrerequisites(t *testing.T) {
	for name, tc := range map[string]struct {
		version    string
		versionErr error
		tmux       bool
		failed     string
	}{
		"broken agy":      {versionErr: errors.New("command failed"), tmux: true, failed: "Antigravity CLI"},
		"empty version":   {version: "\n", tmux: true, failed: "Antigravity CLI"},
		"invalid version": {version: "1.5\x00.25", tmux: true, failed: "Antigravity CLI"},
		"missing tmux":    {version: "1.5.25\n", failed: "tmux"},
	} {
		t.Run(name, func(t *testing.T) {
			fakeConnectionTools(t, "agy", tc.version, tc.versionErr, tc.tmux)
			got, err := InspectConfiguration(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if got.Ready || got.IsolationSupported {
				t.Fatalf("inspection = %+v", got)
			}
			for _, check := range got.Prerequisites {
				if check.OK == (check.Label == tc.failed) {
					t.Fatalf("prerequisites = %+v", got.Prerequisites)
				}
			}
		})
	}
	previous := lookPath
	t.Cleanup(func() { lookPath = previous })
	lookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	got, err := InspectConfiguration(t.Context())
	if err != nil || got.Ready || got.Prerequisites[0].OK || got.Prerequisites[0].Detail == "" {
		t.Fatalf("missing agy: %+v %v", got, err)
	}
}

func TestManagedConnectionInspectsTheSupervisorCLI(t *testing.T) {
	agy := filepath.Join(t.TempDir(), "supervisor-agy")
	fakeConnectionTools(t, agy, "2.0.0\n", nil, true)
	p, _ := newTestPlatform(t)
	p.runtime.cli = agy
	var _ platforms.ConnectionInspector = p
	got, err := p.InspectConnection(t.Context())
	if err != nil || !got.Ready || got.NativeVersion != "2.0.0" {
		t.Fatalf("inspection = %+v %v", got, err)
	}
	standalone, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if got, err := standalone.InspectConnection(t.Context()); err != nil || got.Ready {
		t.Fatalf("read-only inspection = %+v %v", got, err)
	}
}

func TestConnectionInspectionVersionTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fakeConnectionTools(t, "agy", "", nil, true)
		readVersionOutput = func(ctx context.Context, _ string) ([]byte, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		start := time.Now()
		got, err := InspectConfiguration(t.Context())
		if err != nil || got.Ready || got.Prerequisites[0].OK || !got.Prerequisites[1].OK {
			t.Fatalf("inspection after version timeout = %+v, %v", got, err)
		}
		if elapsed := time.Since(start); elapsed != 5*time.Second {
			t.Fatalf("version probe expired after %v, want 5s", elapsed)
		}
	})
}

func TestRunVersionCommandUsesVersionFlag(t *testing.T) {
	agy := filepath.Join(t.TempDir(), "fake-agy")
	testutil.WriteScript(t, agy, "#!/bin/sh\n[ \"$#\" = 1 ] && [ \"$1\" = --version ] || exit 9\nprintf '1.5.25\\n'\n")
	// This only checks subprocess wiring. The deadline is tested with a fake clock.
	out, err := runVersionCommand(t.Context(), agy)
	if err != nil || string(out) != "1.5.25\n" {
		t.Fatalf("version command = %q, %v", out, err)
	}
}

func TestExplicitRecheckRefreshesModelCatalog(t *testing.T) {
	p, _ := newTestPlatform(t)
	list := filepath.Join(t.TempDir(), "models")
	agy := filepath.Join(t.TempDir(), "fake-agy")
	testutil.WriteScript(t, agy, "#!/bin/sh\n[ \"$1\" = models ] && cat '"+list+"'\nexit 0\n")
	p.runtime.cli = agy
	models := func() string {
		t.Helper()
		cat, err := p.LiveDirectoryCatalog(t.Context(), platforms.DirectoryCatalogRequest{})
		if err != nil || len(cat.Models.Models) != 1 {
			t.Fatalf("catalog = %+v, %v", cat, err)
		}
		return cat.Models.Models[0].Model
	}
	if err := os.WriteFile(list, []byte("old-model  Old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := models(); got != "old-model" {
		t.Fatalf("first = %q", got)
	}
	if err := os.WriteFile(list, []byte("new-model  New\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := models(); got != "old-model" {
		t.Fatalf("cached = %q", got)
	}
	// Routine readiness inspection keeps the warm catalog.
	if _, err := p.InspectConnection(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := models(); got != "old-model" {
		t.Fatalf("after inspection = %q", got)
	}
	p.RefreshModelCatalog()
	if got := models(); got != "new-model" {
		t.Fatalf("after explicit recheck = %q", got)
	}
}
