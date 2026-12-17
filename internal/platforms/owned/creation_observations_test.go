package owned

import (
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/sessioncompaction"
	"github.com/ocman/ocman/internal/sessionplan"
	"github.com/ocman/ocman/internal/sessionusage"
)

// Providers report usage, plans and compactions while a session is still
// being created. An error would end the whole provider stream and replay it
// until creation completes, stalling every session's live events. These
// observations are kept instead and end up under the session's Ocman ID.
func TestObservationsDuringCreationDoNotStallTheProviderStream(t *testing.T) {
	a, _, store := fixture(t)
	reservation, _, err := store.Reserve(t.Context(), sessioncatalog.Reservation{OwnerID: "owner", Platform: "test", Directory: "/repo", Origin: sessioncatalog.User, RequestKey: "creating", PayloadHash: strings.Repeat("c", 64)})
	if err != nil {
		t.Fatal(err)
	}
	instance, err := a.history.FindInstance(t.Context(), "owner", "test", "source")
	if err != nil {
		t.Fatal(err)
	}
	usage := sessionusage.ReportedUsage{Used: 4, Size: 10, ObservedAt: 1}
	// Before the native ID is attached, nothing names the Ocman session yet.
	if err := a.recordReportedUsage(t.Context(), "new-native", usage); err != nil {
		t.Fatalf("usage before attach stalled the stream: %v", err)
	}
	if _, err := a.finishNativeCreation(t.Context(), reservation, &platforms.CreateSessionResponse{ID: "new-native"}, nil, &platforms.CreationIdentity{}); err != nil {
		t.Fatal(err)
	}
	// Attached but still configuring: the Ocman ID is known and stable.
	if err := a.recordSessionPlan(t.Context(), "new-native", sessionplan.Change{Plan: sessionplan.Plan{ID: "p", Kind: "markdown", Markdown: "plan"}, ObservedAt: 2}); err != nil {
		t.Fatalf("plan while configuring stalled the stream: %v", err)
	}
	if err := a.recordCompaction(t.Context(), "new-native", sessioncompaction.Patch{ID: "c", ObservedAt: 3}); err != nil {
		t.Fatalf("compaction while configuring stalled the stream: %v", err)
	}
	if u, err := a.history.ReportedUsage(t.Context(), instance.ID, reservation.ID); err != nil || u == nil || u.Used != 4 {
		t.Fatalf("usage reported before attach not moved to the Ocman ID: %+v %v", u, err)
	}
	if plans, err := a.history.SessionPlans(t.Context(), instance.ID, reservation.ID); err != nil || len(plans) != 1 {
		t.Fatalf("plan while configuring not stored under the Ocman ID: %+v %v", plans, err)
	}
	if entries, err := a.history.SessionCompactions(t.Context(), instance.ID, reservation.ID); err != nil || len(entries) != 1 {
		t.Fatalf("compaction while configuring not stored under the Ocman ID: %+v %v", entries, err)
	}
	if natives, err := a.history.UnkeyedSessionObservations(t.Context(), instance.ID); err != nil || len(natives) != 0 {
		t.Fatalf("native keys remain after attach: %v %v", natives, err)
	}
}
