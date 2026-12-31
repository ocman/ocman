package acpbackend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/providerprotocol"
)

// nativeTranscript returns completed native turns for alternating user
// prompts and assistant answers, in transcript order.
func nativeTranscript(texts ...string) *db.HistorySnapshot {
	snapshot := &db.HistorySnapshot{Partial: true}
	for i, text := range texts {
		id := fmt.Sprintf("%s:step:%d", fakeID, i+1)
		data := fmt.Sprintf(`{"role":"user","time":{"created":%d}}`, i+1)
		if i%2 == 1 {
			data = fmt.Sprintf(`{"role":"assistant","time":{"created":%d,"completed":%d},"finish":"stop"}`, i+1, i+1)
		}
		part, _ := json.Marshal(map[string]string{"type": "text", "text": text})
		snapshot.Messages = append(snapshot.Messages, db.Message{ID: id, SessionID: fakeID, TimeCreated: int64(i + 1), Data: json.RawMessage(data)})
		snapshot.Parts = append(snapshot.Parts, db.Part{ID: id + ":text", MessageID: id, SessionID: fakeID, Data: part})
	}
	return snapshot
}

// twoAnswers is a prompt followed by an interrupted answer step and a
// completed one.
func twoAnswers() *db.HistorySnapshot {
	native := nativeTranscript("p", "a", "b")
	native.Messages[1].Data = json.RawMessage(`{"role":"assistant","time":{"created":2}}`)
	native.Messages[2].Data = json.RawMessage(`{"role":"assistant","time":{"created":3,"completed":3},"finish":"stop"}`)
	return native
}

func settleTurn(t *testing.T, b *backend, prompt string) {
	t.Helper()
	call(t, b, http.MethodPost, "/sessions/"+fakeID+"/send", fmt.Sprintf(`{"Message":%q}`, prompt), 204, nil)
	waitStatus(t, b, db.StatusDone)
}

func confirmAndAck(t *testing.T, b *backend, native *db.HistorySnapshot) {
	t.Helper()
	path := "/sessions/" + fakeID
	var snapshot providerprotocol.Snapshot
	call(t, b, http.MethodGet, path+"/snapshot", "", 200, &snapshot)
	data, err := json.Marshal(HistoryConfirmation(native))
	if err != nil {
		t.Fatal(err)
	}
	call(t, b, http.MethodPost, path+"/history-confirmed", string(data), 204, nil)
	call(t, b, http.MethodPost, path+"/ack", fmt.Sprintf(`{"sequence":%d}`, snapshot.Cursor), 204, nil)
	replayed, err := b.snapshot(t.Context(), fakeID)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range replayed {
		if strings.Contains(string(ev.Properties), "agy-live-") {
			t.Fatalf("snapshot still replays a live message next to native history: %s", ev.Properties)
		}
	}
	if got, want := b.lifecycle(b.get(fakeID)).LatestMessageID, native.Messages[len(native.Messages)-1].ID; got != want {
		t.Fatalf("latest message %q, want %q", got, want)
	}
}

func lagSession(t *testing.T) (*backend, *historyResult) {
	t.Helper()
	opts := testOptions(t)
	installFakeAgent(t, opts)
	b, stop := testBackend(t, opts)
	t.Cleanup(stop)
	history := &historyResult{}
	b.history = history
	var created platforms.CreateSessionResponse
	call(t, b, http.MethodPost, "/sessions", `{}`, 200, &created)
	if created.ID != fakeID {
		t.Fatalf("created = %+v", created)
	}
	return b, history
}

func TestLocatePlacesOnlyUnambiguousTurns(t *testing.T) {
	live := func(prompt string) settledTurn {
		return settledTurn{view: []messageView{{id: "live-user", role: "user", text: prompt}, {id: "live-answer", role: "assistant", text: "a"}}}
	}
	after := func(turn settledTurn, id string) settledTurn {
		turn.baseline = baseline{after: id, known: true}
		return turn
	}
	skip := func(turn settledTurn, n int) settledTurn {
		turn.baseline.skip = n
		return turn
	}
	unfinished := func(turn settledTurn) settledTurn {
		turn.unfinished = true
		return turn
	}
	step := func(n int) string { return fmt.Sprintf("%s:step:%d", fakeID, n) }
	withToolOnly := func() *db.HistorySnapshot {
		snap := nativeTranscript("p", "a", "q", "a")
		toolOnly := db.Message{ID: fakeID + ":step:tool", SessionID: fakeID, TimeCreated: 2, Data: json.RawMessage(`{"role":"assistant","time":{"created":2,"completed":2},"finish":"stop"}`)}
		snap.Messages = append([]db.Message{snap.Messages[0], toolOnly}, snap.Messages[1:]...)
		snap.Parts = append(snap.Parts, db.Part{ID: toolOnly.ID + ":tool:0", MessageID: toolOnly.ID, SessionID: fakeID, Data: json.RawMessage(`{"type":"tool","tool":"read"}`)})
		return snap
	}
	withBoundaryTool := func() *db.HistorySnapshot {
		snap := nativeTranscript("p", "a", "q", "a")
		toolOnly := db.Message{ID: fakeID + ":step:boundary", SessionID: fakeID, TimeCreated: 3, Data: json.RawMessage(`{"role":"assistant","time":{"created":3,"completed":3},"finish":"stop"}`)}
		snap.Messages = append([]db.Message{snap.Messages[0], snap.Messages[1], toolOnly}, snap.Messages[2:]...)
		snap.Parts = append(snap.Parts, db.Part{ID: toolOnly.ID + ":tool:0", MessageID: toolOnly.ID, SessionID: fakeID, Data: json.RawMessage(`{"type":"tool","tool":"read"}`)})
		return snap
	}
	withDroppedTool := func() *db.HistorySnapshot {
		snap := nativeTranscript("x", "y", "p", "a", "q", "a")
		toolOnly := db.Message{ID: fakeID + ":step:dropped-tool", SessionID: fakeID, TimeCreated: 2, Data: json.RawMessage(`{"role":"assistant","time":{"created":2,"completed":2},"finish":"stop"}`)}
		snap.Messages = append([]db.Message{snap.Messages[0], toolOnly}, snap.Messages[1:]...)
		snap.Parts = append(snap.Parts, db.Part{ID: toolOnly.ID + ":tool:0", MessageID: toolOnly.ID, SessionID: fakeID, Data: json.RawMessage(`{"type":"tool","tool":"read"}`)})
		return snap
	}
	for name, tc := range map[string]struct {
		native *db.HistorySnapshot
		turns  []settledTurn
		placed []string // first native ID per turn, "" when unplaced
	}{
		"later turn already written":       {nativeTranscript("p", "a", "q", "a"), []settledTurn{after(live("p"), "")}, []string{step(1)}},
		"chained turns":                    {nativeTranscript("p", "a", "q", "a"), []settledTurn{after(live("p"), ""), live("q")}, []string{step(1), step(3)}},
		"skips tool-only assistant steps":  {withToolOnly(), []settledTurn{after(live("p"), ""), live("q")}, []string{step(1), step(3)}},
		"skips tool-only step at boundary": {withBoundaryTool(), []settledTurn{after(live("p"), ""), live("q")}, []string{step(1), step(3)}},
		"skip budget ignores tool-only":    {withDroppedTool(), []settledTurn{skip(after(live("p"), ""), 2), live("q")}, []string{step(3), step(5)}},
		"repeated prompt not yet written":  {nativeTranscript("p", "a"), []settledTurn{after(live("p"), step(2))}, []string{""}},
		"unknown baseline alone":           {nativeTranscript("p", "a"), []settledTurn{live("p")}, []string{""}},
		"unknown first turn":               {nativeTranscript("o", "a", "p", "a", "q", "a"), []settledTurn{live("p"), after(live("q"), step(4))}, []string{"", ""}},
		"stops at first mismatch":          {nativeTranscript("p", "a", "x", "a", "q", "a"), []settledTurn{after(live("p"), ""), live("q"), live("q")}, []string{step(1), "", ""}},
		"missing baseline message":         {nativeTranscript("p", "a"), []settledTurn{after(live("p"), "gone")}, []string{""}},
		"skips a dropped turn":             {nativeTranscript("x", "y", "p", "a", "q", "a"), []settledTurn{skip(after(live("p"), ""), 2), live("q")}, []string{step(3), step(5)}},
		"skips no further than dropped":    {nativeTranscript("x", "y", "x", "y", "p", "a"), []settledTurn{skip(after(live("p"), ""), 2)}, []string{""}},
		"skipping turn not yet written":    {nativeTranscript("p", "a"), []settledTurn{skip(after(live("p"), step(2)), 2)}, []string{""}},
		"finished turn, unfinished answer": {interruptedAnswer(nativeTranscript("p", "a")), []settledTurn{after(live("p"), "")}, []string{""}},
		"unfinished turn, unfinished answer": {interruptedAnswer(nativeTranscript("p", "a")), []settledTurn{unfinished(after(live("p"), ""))},
			[]string{step(1)}},
		"unfinished turn, earlier answer unfinished": {twoAnswers(), []settledTurn{unfinished(after(settledTurn{view: []messageView{
			{role: "user", text: "p"}, {role: "assistant", text: "a"}, {role: "assistant", text: "b"}}}, ""))}, []string{""}},
	} {
		t.Run(name, func(t *testing.T) {
			got := locate(tc.native, tc.turns)
			for i, want := range tc.placed {
				first := ""
				if got[i] != nil {
					first = got[i][0].id
				}
				if first != want {
					t.Fatalf("turn %d placed at %q, want %q", i, first, want)
				}
			}
		})
	}
}

// Releasing the chain in order hands its native end to the active turn, so a
// failed baseline read for that turn still has a known start.
func TestReleasedChainAnchorsActiveTurn(t *testing.T) {
	dir := t.TempDir()
	b, stop := testBackend(t, Options{Agent: agyAgent(), CLI: filepath.Join(dir, "never-started"), Root: filepath.Join(dir, "managed"), Dir: dir,
		Spool: filepath.Join(dir, "spool"), StateDir: filepath.Join(dir, "state")})
	defer stop()
	native := nativeTranscript("p", "a", "q", "a")
	first := []messageView{{id: "live-user", role: "user", text: "p"}, {id: "live-answer", role: "assistant", text: "a"}}
	second := []messageView{{id: native.Messages[2].ID, role: "user", text: "q", native: true},
		{id: native.Messages[3].ID, role: "assistant", text: "a", completed: 4, native: true}}
	active := &turn{}
	s := &session{id: fakeID, dir: dir, status: db.StatusBusy, latest: second[1], turn: active, retained: []settledTurn{
		{prefix: "first", baseline: baseline{known: true}, view: first}, {prefix: "second", view: second}}}
	b.sessions[fakeID] = s
	b.history = &testHistory{snapshot: native}
	if err := b.confirmHistory(t.Context(), s, HistoryConfirmation(native)); err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(s.retained) != 0 || active.baseline != (baseline{after: native.Messages[3].ID, known: true}) || s.latest.id != native.Messages[3].ID {
		t.Fatalf("retained %+v, active baseline %+v, latest %q", s.retained, active.baseline, s.latest.id)
	}
}

// A follow-up turn reaching the native transcript before the earlier turn
// reconciled must not strand the earlier turn.
func TestRetainedTurnsReconcileWhenNativeHistoryLagsBehindTwoTurns(t *testing.T) {
	b, history := lagSession(t)
	settleTurn(t, b, "one")
	settleTurn(t, b, "two")
	native := nativeTranscript("one", "first second", "two", "first second")
	history.snapshot.Store(native)
	confirmAndAck(t, b, native)
	// With nothing retained, the reconciled native end anchors a turn whose
	// own baseline read fails.
	history.err = errors.New("native transcript temporarily unavailable")
	settleTurn(t, b, "three")
	history.err = nil
	native = nativeTranscript("one", "first second", "two", "first second", "three", "first second")
	history.snapshot.Store(native)
	confirmAndAck(t, b, native)
}

type flakyHistory struct {
	failures atomic.Int32
	snapshot atomic.Pointer[db.HistorySnapshot]
}

func (h *flakyHistory) HistorySnapshot(context.Context, string) (*db.HistorySnapshot, error) {
	if h.failures.Add(-1) >= 0 {
		return nil, errors.New("native transcript temporarily unavailable")
	}
	return h.snapshot.Load(), nil
}

// After a restart nothing anchors a session's first turn, so an unreadable
// native transcript must refuse admission rather than strand the turn.
func TestUnanchoredTurnNeedsReadableBaseline(t *testing.T) {
	b, _ := lagSession(t)
	s := b.get(fakeID)
	b.mu.Lock()
	s.fresh = false // as restored after a supervisor restart
	b.mu.Unlock()
	history := &flakyHistory{}
	history.snapshot.Store(nativeTranscript("old", "first second"))
	history.failures.Store(1 << 20)
	b.history = history
	call(t, b, http.MethodPost, "/sessions/"+fakeID+"/send", `{"Message":"one"}`, http.StatusConflict, nil)
	if b.sup.Active(fakeID) || b.lifecycle(s).Status != db.StatusDone {
		t.Fatalf("a refused send was admitted: %+v", b.lifecycle(s))
	}
	// A transient failure within the retry window still admits the turn.
	history.failures.Store(2)
	settleTurn(t, b, "one")
	native := nativeTranscript("old", "first second", "one", "first second")
	history.snapshot.Store(native)
	confirmAndAck(t, b, native)
}
