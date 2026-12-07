package sessionsvc

import (
	"testing"

	"github.com/ocman/ocman/internal/platforms"
)

func TestCreateRoutineInvalidRulesDoesNotCreateOrLink(t *testing.T) {
	p := &fakePlatform{id: "opencode", available: true}
	svc := New(&fakeRegistry{byID: map[platforms.ID]platforms.Platform{"opencode": p}}, Hooks{})
	_, err := svc.CreateRoutine(t.Context(), "opencode", platforms.CreateSessionRequest{Directory: "/repo"}, []platforms.PermissionRule{{Action: "allow"}}, "rt", func(string) error { t.Fatal("linked invalid session"); return nil })
	if err == nil || len(p.creates) != 0 {
		t.Fatalf("error=%v, creates=%d", err, len(p.creates))
	}
}
