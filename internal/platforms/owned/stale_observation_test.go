package owned

import (
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

// staleNative still caches a busy turn of a supervisor whose event stream it
// lost, as Codex does after a crash.
type staleNative struct {
	*nativePlatform
	observed map[string]platforms.LiveState
}

func (p *staleNative) CachedSessionObservations() map[string]platforms.LiveState { return p.observed }

func TestStoredStatusIgnoresStateOfALostSupervisor(t *testing.T) {
	a, native, id := storedFixture(t)
	p := &staleNative{nativePlatform: native, observed: map[string]platforms.LiveState{"native": {Status: "busy"}}}
	a.native = p
	status := func() (db.SessionStatus, db.SessionStatus) {
		t.Helper()
		rows, err := a.Sessions(t.Context(), "", 0)
		if err != nil || len(rows) != 1 {
			t.Fatalf("sessions = %+v %v", rows, err)
		}
		one, err := a.storedStatus(t.Context(), id, "")
		if err != nil {
			t.Fatal(err)
		}
		return rows[0].Status, one
	}
	if listed, one := status(); listed != db.StatusBusy || one != db.StatusBusy {
		t.Fatalf("running turn = %s, %s", listed, one)
	}
	p.observed = nil
	if listed, one := status(); listed == db.StatusBusy || one == db.StatusBusy {
		t.Fatalf("lost supervisor still reads %s, %s", listed, one)
	}
}
