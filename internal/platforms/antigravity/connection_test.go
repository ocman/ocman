package antigravity

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/testutil"
)

func fakeConnectionTools(t *testing.T, version string, tmux bool) string {
	t.Helper()
	dir := t.TempDir()
	agy := filepath.Join(dir, "agy")
	if err := os.WriteFile(agy, []byte("#!/bin/sh\n[ \"$1\" = --version ] || exit 9\n"+version+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	previous := lookPath
	t.Cleanup(func() { lookPath = previous })
	lookPath = func(name string) (string, error) {
		switch {
		case name == "agy" || name == agy:
			return agy, nil
		case name == "tmux" && tmux:
			return "/usr/bin/tmux", nil
		}
		return "", exec.ErrNotFound
	}
	return agy
}

func TestConnectionInspectionReportsOnlyLocalPrerequisites(t *testing.T) {
	fakeConnectionTools(t, "echo 1.5.25", true)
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
		version string
		tmux    bool
		failed  string
	}{
		"broken agy":   {version: "exit 1", tmux: true, failed: "Antigravity CLI"},
		"missing tmux": {version: "echo 1.5.25", failed: "tmux"},
	} {
		t.Run(name, func(t *testing.T) {
			fakeConnectionTools(t, tc.version, tc.tmux)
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
	agy := fakeConnectionTools(t, "echo 2.0.0", true)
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
