package owned

import (
	"testing"

	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/sessionusage"
)

// Startup maps observations stored under native IDs before v35 to the Ocman
// session. A native session the catalogue never bound gets an Ocman ID, so its
// history is kept rather than dropped.
func TestStartupRekeysNativeSessionObservations(t *testing.T) {
	a, p, store := fixture(t)
	publish(t, a, p.rows...)
	row, err := store.FindBinding(t.Context(), a.binding("native"))
	if err != nil {
		t.Fatal(err)
	}
	instance, err := a.history.FindInstance(t.Context(), "owner", "test", "source")
	if err != nil {
		t.Fatal(err)
	}
	for _, native := range []string{"native", "never-bound"} {
		if err := a.history.RecordReportedUsage(t.Context(), instance.ID, native, sessionusage.ReportedUsage{Used: 3, Size: 10, ObservedAt: 1}); err != nil {
			t.Fatal(err)
		}
	}
	if err := rekeySessionObservations(t.Context(), a.history, store, "owner", "test"); err != nil {
		t.Fatal(err)
	}
	if natives, err := a.history.UnkeyedSessionObservations(t.Context(), instance.ID); err != nil || len(natives) != 0 {
		t.Fatalf("native keys remain: %v %v", natives, err)
	}
	if u, err := a.history.ReportedUsage(t.Context(), instance.ID, row.ID); err != nil || u == nil || u.Used != 3 {
		t.Fatalf("usage not addressed by Ocman ID: %+v %v", u, err)
	}
	adopted, err := store.FindBinding(t.Context(), a.binding("never-bound"))
	if err != nil || !sessioncatalog.IsID(adopted.ID) || adopted.CreationState != sessioncatalog.Ready {
		t.Fatalf("unbound native session not given an Ocman ID: %+v %v", adopted, err)
	}
	if u, err := a.history.ReportedUsage(t.Context(), instance.ID, adopted.ID); err != nil || u == nil || u.Used != 3 {
		t.Fatalf("unbound native usage dropped: %+v %v", u, err)
	}
	if err := rekeySessionObservations(t.Context(), a.history, store, "owner", "test"); err != nil {
		t.Fatalf("repeat rekey: %v", err)
	}
}
