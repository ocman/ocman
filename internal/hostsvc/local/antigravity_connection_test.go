package local

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platformconnections"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state/statetest"
)

func TestAntigravityConnectionUsesTheExistingSignInAndShowsPrerequisites(t *testing.T) {
	native := filepath.Join(t.TempDir(), "antigravity-cli")
	store := platformconnections.New(statetest.Open(t, platformconnections.Schema)).WithAntigravityDirectory(native)
	if _, err := store.Initialize(t.Context(), platformconnections.Seed{}); err != nil {
		t.Fatal(err)
	}
	h := New(Deps{StateDir: t.TempDir(), ConnectionStore: store, ConnectionConfigurations: map[string]hostsvc.ConnectionConfiguration{
		"antigravity": {Label: "Antigravity", ExistingDirectory: native},
	}})
	if _, err := h.PreparePlatformConnection(t.Context(), hostsvc.ConnectionSetupRequest{Kind: "antigravity", Configuration: "isolated"}); !errors.Is(err, platforms.ErrUnsupported) {
		t.Fatalf("isolated Antigravity setup: %v", err)
	}
	r, err := h.PreparePlatformConnection(t.Context(), hostsvc.ConnectionSetupRequest{Kind: "antigravity", Configuration: "existing"})
	if err != nil || r.Directory != native {
		t.Fatalf("existing Antigravity setup: %+v %v", r, err)
	}

	original := lookPath
	t.Cleanup(func() { lookPath = original })
	lookPath = func(bin string) (string, error) { return "/bin/" + bin, nil }
	doctorHas := func() bool {
		for _, check := range h.Doctor(t.Context()) {
			if check.ID == "agy" {
				return true
			}
		}
		return false
	}
	if doctorHas() {
		t.Fatal("Doctor checked agy before Antigravity was enabled")
	}
	if _, err := h.SavePlatformConnection(t.Context(), r.ID, "Antigravity", true); err != nil {
		t.Fatal(err)
	}
	if !doctorHas() {
		t.Fatal("Doctor omitted agy for an enabled Antigravity connection")
	}
	tmuxRequired := false
	for _, check := range h.Doctor(t.Context()) {
		tmuxRequired = tmuxRequired || (check.ID == "tmux" && check.Required)
	}
	if !tmuxRequired {
		t.Fatal("Doctor did not require tmux for Antigravity")
	}
}
