package local

import (
	"context"
	"testing"

	"github.com/ocman/ocman/internal/ocruntime"
)

func TestV2RejectsProjectReplacementBeforeCallbacks(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run(map[bool]string{false: "ensure", true: "restart"}[restart], func(t *testing.T) {
			h, rt, _, _, _ := v2Host(t)
			repo := initRepo(t)
			h.setInstance(repo, &ocruntime.Instance{Endpoint: "old", ID: "legacy", RepoRoot: repo})
			rt.probe = func(*ocruntime.Instance) bool { t.Error("probed wrong v2 root"); return false }
			h.deps.BeforeReplace = func(context.Context, string, string) error { t.Error("prepared wrong v2 root"); return nil }
			h.deps.ReplacementStopped = func(context.Context, string) (bool, error) {
				t.Error("consulted replacement for wrong v2 root")
				return false, nil
			}
			fn := h.ensureLocked
			if restart {
				fn = h.restartLocked
			}
			if _, err := fn(t.Context(), repo); err == nil || rt.stopCount() != 0 || rt.launchCount() != 0 {
				t.Fatalf("wrong v2 root replaced: %v", err)
			}
		})
	}
}
