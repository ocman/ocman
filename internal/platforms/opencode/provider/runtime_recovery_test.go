package opencode

import (
	"errors"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/opencode/api"
)

func TestWorktreeRuntimeSessionsLeaveOutCreationTimes(t *testing.T) {
	a := New(v2HistoryDB(t), nil, nil, ocapi.Auth{})
	rows, err := a.WorktreeRuntimeSessions(t.Context())
	if err != nil || len(rows) != 1 || rows[0].ID != "ses_a" || rows[0].Directory != "/repo" || rows[0].TimeCreated != 0 {
		t.Fatalf("sessions %+v: %v", rows, err)
	}
	// The identity migration still gets them.
	if rows, err := a.GetSessionIdentities(t.Context()); err != nil || rows[0].TimeCreated != 1 {
		t.Fatalf("identities %+v: %v", rows, err)
	}
	if life, err := a.WorktreeRuntimeLifecycle(t.Context(), "ses_a"); err != nil || life.LatestMessageID != "msg_user" {
		t.Fatalf("lifecycle %+v: %v", life, err)
	}
	missing := New(nil, nil, nil, ocapi.Auth{})
	if _, err := missing.WorktreeRuntimeSessions(t.Context()); !errors.Is(err, platforms.ErrNotFound) {
		t.Fatalf("missing database looked empty: %v", err)
	}
}
