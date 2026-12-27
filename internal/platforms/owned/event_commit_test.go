package owned

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/state/statetest"
	"github.com/ocman/ocman/internal/statev2/statev2test"
	"github.com/ocman/ocman/internal/testutil"
)

// An event can arrive while the write that publishes its session is still
// committing. It must be delivered under the Ocman ID, not dropped because the
// last committed state still says the session is being created.
func TestSessionEventSurvivesCommittingPublication(t *testing.T) {
	core := statetest.Open(t, sessioncatalog.Schema)
	store, err := sessioncatalog.New(core)
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(t.Context(), &nativePlatform{id: "test", source: "source"}, store, statev2test.Open(t), "owner")
	if err != nil {
		t.Fatal(err)
	}
	row, _, err := a.store.Reserve(t.Context(), sessioncatalog.Reservation{RequestKey: "event", PayloadHash: strings.Repeat("ab", 32),
		OwnerID: a.owner, Platform: string(a.ID()), Directory: "/repo", Title: "event", Origin: sessioncatalog.User})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.store.Attach(t.Context(), row.ID, a.binding("event-native")); err != nil {
		t.Fatal(err)
	}
	frame := []byte("data: {\"type\":\"session.created\",\"properties\":{\"info\":{\"id\":\"event-native\"}}}\n\n")
	var out bytes.Buffer
	if _, err := a.SessionEventWriter(t.Context(), &out).Write(frame); err != nil || out.Len() != 0 {
		t.Fatalf("event for an unpublished session: %q %v; want it suppressed", out.String(), err)
	}

	tx, err := core.SQL().BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`UPDATE session_catalog SET creation_state='ready' WHERE id=?`, row.ID); err != nil {
		t.Fatal(err)
	}
	waits := core.SQL().Stats().WaitCount
	done := make(chan error, 1)
	go func() {
		_, err := a.SessionEventWriter(t.Context(), &out).Write(frame)
		done <- err
	}()
	testutil.WaitFor(t, 5*time.Second, "the event to wait for the publishing commit", func() bool {
		return len(done) == 1 || core.SQL().Stats().WaitCount > waits
	})
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), row.ID) {
		t.Fatalf("event was dropped while its session was being published: %q", out.String())
	}
}
