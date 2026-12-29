package backend

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/providerprotocol"
)

// interruptedAnswer marks the transcript's final assistant step as stopped
// before agy finished it, as a cancelled turn leaves it.
func interruptedAnswer(snapshot *db.HistorySnapshot) *db.HistorySnapshot {
	last := &snapshot.Messages[len(snapshot.Messages)-1]
	last.Data = json.RawMessage(fmt.Sprintf(`{"role":"assistant","time":{"created":%d}}`, last.TimeCreated))
	return snapshot
}

func ackCursor(t *testing.T, b *backend, status int) {
	t.Helper()
	path := "/sessions/" + fakeID
	var snapshot providerprotocol.Snapshot
	call(t, b, http.MethodGet, path+"/snapshot", "", 200, &snapshot)
	call(t, b, http.MethodPost, path+"/ack", fmt.Sprintf(`{"sequence":%d}`, snapshot.Cursor), status, nil)
}

// A turn aborted before its prompt reached agy never enters native history,
// so its live view is retracted rather than retained.
func TestTurnAbortedBeforePromptIsNotRetained(t *testing.T) {
	b, history := lagSession(t)
	s := b.get(fakeID)
	c, err := b.ensureClient(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	tr := &turn{returned: make(chan struct{}), prefix: "agy-live-aborted", baseline: baseline{known: true}}
	tr.ctx, tr.cancel = context.WithCancel(b.ctx)
	if err := b.sup.BeginTurn(fakeID, func() {
		b.mu.Lock()
		s.turn, s.status, s.view = tr, db.StatusBusy, nil
		b.mu.Unlock()
	}); err != nil {
		t.Fatal(err)
	}
	tr.cancel() // abort lands between admission and session/prompt
	b.run(c, s, tr, "never sent", nil, nil, nil)
	if got := b.lifecycle(s).Status; got != db.StatusInterrupted {
		t.Fatalf("status %s", got)
	}
	ackCursor(t, b, http.StatusNoContent)
	settleTurn(t, b, "one")
	native := nativeTranscript("one", "first second")
	history.snapshot.Store(native)
	confirmAndAck(t, b, native)
}

// A turn cancelled mid-stream leaves an unfinished native answer, which is
// still the native record of that turn.
func TestInterruptedTurnReconcilesWithUnfinishedNativeAnswer(t *testing.T) {
	b, history := lagSession(t)
	native := interruptedAnswer(nativeTranscript("abort", "first second"))
	call(t, b, http.MethodPost, "/sessions/"+fakeID+"/send", `{"Message":"abort"}`, 204, nil)
	waitChunks(t, b)
	history.snapshot.Store(native)
	call(t, b, http.MethodPost, "/sessions/"+fakeID+"/abort", `{}`, 204, nil)
	waitStatus(t, b, db.StatusInterrupted)
	confirmAndAck(t, b, native)
}

// A failed prompt may or may not have reached native history. Its live view
// holds acknowledgment only until native history had time to show it.
func TestFailedPromptMissingFromNativeHistoryIsEventuallyRetracted(t *testing.T) {
	b, history := lagSession(t)
	call(t, b, http.MethodPost, "/sessions/"+fakeID+"/send", `{"Message":"rpc-error"}`, 204, nil)
	waitStatus(t, b, db.StatusError)
	settleTurn(t, b, "one")
	native := nativeTranscript("one", "first second")
	history.snapshot.Store(native)
	data, err := json.Marshal(HistoryConfirmation(native))
	if err != nil {
		t.Fatal(err)
	}
	call(t, b, http.MethodPost, "/sessions/"+fakeID+"/history-confirmed", string(data), 204, nil)
	ackCursor(t, b, http.StatusConflict) // the failed turn may still reach native history
	expireRetained(b)
	confirmAndAck(t, b, native)
}

// A failed prompt agy never recorded changes no native file, so ingestion
// never confirms again. Acknowledgment itself must let the expired turn go.
func TestFailedPromptExpiresWithoutFurtherConfirmation(t *testing.T) {
	b, _ := lagSession(t)
	call(t, b, http.MethodPost, "/sessions/"+fakeID+"/send", `{"Message":"rpc-error"}`, 204, nil)
	waitStatus(t, b, db.StatusError)
	ackCursor(t, b, http.StatusConflict)
	expireRetained(b)
	ackCursor(t, b, http.StatusNoContent)
	assertNoLiveReplay(t, b)
}

// An idle session nobody acknowledges is also swept.
func TestSweepReleasesExpiredIdleTurns(t *testing.T) {
	b, _ := lagSession(t)
	call(t, b, http.MethodPost, "/sessions/"+fakeID+"/send", `{"Message":"rpc-error"}`, 204, nil)
	waitStatus(t, b, db.StatusError)
	b.sweepRetained(t.Context())
	if b.canAck(b.get(fakeID)) {
		t.Fatal("swept a turn before it expired")
	}
	expireRetained(b)
	b.sweepRetained(t.Context())
	if !b.canAck(b.get(fakeID)) {
		t.Fatal("sweep kept an expired turn")
	}
	assertNoLiveReplay(t, b)
}

func assertNoLiveReplay(t *testing.T, b *backend) {
	t.Helper()
	replayed, err := b.snapshot(t.Context(), fakeID)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range replayed {
		if strings.Contains(string(ev.Properties), "agy-live-") {
			t.Fatalf("snapshot still replays a retracted live message: %s", ev.Properties)
		}
	}
}

// A failed prompt that agy did record is placed like any other turn.
func TestFailedPromptInNativeHistoryReconciles(t *testing.T) {
	b, history := lagSession(t)
	call(t, b, http.MethodPost, "/sessions/"+fakeID+"/send", `{"Message":"rpc-error"}`, 204, nil)
	waitStatus(t, b, db.StatusError)
	settleTurn(t, b, "one")
	native := nativeTranscript("rpc-error", "one", "first second")
	native.Messages[1].Data = json.RawMessage(`{"role":"user","time":{"created":2}}`)
	native.Messages[2].Data = json.RawMessage(`{"role":"assistant","time":{"created":3,"completed":3},"finish":"stop"}`)
	history.snapshot.Store(native)
	confirmAndAck(t, b, native)
}

// Backpressure from turns native history never recorded lifts once they
// expire, even when ingestion stopped confirming.
func TestExpiredTurnsLiftBackpressure(t *testing.T) {
	b, history := lagSession(t)
	s := b.get(fakeID)
	b.mu.Lock()
	for i := range maxRetainedTurns {
		s.retained = append(s.retained, settledTurn{prefix: fmt.Sprint(i), baseline: baseline{known: true},
			view: []messageView{{id: fmt.Sprintf("agy-live-%d:user", i), role: "user", text: "lost"}}, settled: time.Now()})
	}
	b.mu.Unlock()
	call(t, b, http.MethodPost, "/sessions/"+fakeID+"/send", `{"Message":"one"}`, http.StatusConflict, nil)
	expireRetained(b)
	settleTurn(t, b, "one")
	native := nativeTranscript("one", "first second")
	history.snapshot.Store(native)
	confirmAndAck(t, b, native)
}

// expireRetained ages every retained turn past retainTimeout.
func expireRetained(b *backend) {
	s := b.get(fakeID)
	b.mu.Lock()
	defer b.mu.Unlock()
	for i := range s.retained {
		s.retained[i].settled = s.retained[i].settled.Add(-retainTimeout)
	}
}
