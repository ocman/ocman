package claudeprovider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/providersupervisor"
)

const oneTurn = `{"direction":"stdin","message":{"type":"user"}}
{"direction":"stdout","message":{"type":"result","subtype":"success","is_error":false,"result":"done"}}
`

// Every turn publishes exactly one idle edge, and none is left to retry.
func TestEveryTurnSettlesOnce(t *testing.T) {
	h, _ := promptHarness(t, writeFixture(t, oneTurn), nil)
	id := h.create(t)
	for n := 1; n <= 3; n++ {
		h.turn(t, id, n)
	}
	time.Sleep(100 * time.Millisecond)
	if s, _, idles := h.events.get(id); s != db.StatusDone || idles != 3 {
		t.Fatalf("status=%s idles=%d, want done and 3", s, idles)
	}
	h.live.mu.Lock()
	unsettled := len(h.live.unsettled) + len(h.live.settling)
	h.live.mu.Unlock()
	if unsettled != 0 || h.supervisorActive(id) || !drainIdle(t, h) {
		t.Fatal("a settled turn is still owned")
	}
}

// reconnectHeadless opens and closes a headless stream at the supervisor's
// current cursor, as a reconnecting watcher does: pending prompts are
// re-delivered, and the stream's end prunes.
func reconnectHeadless(t *testing.T, h *liveHarness, id string) {
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, "/events?consumer=headless&after="+strconv.FormatUint(cursor(t, h, id), 10), nil).WithContext(ctx)
	h.live.sup.ServeHTTP(httptest.NewRecorder(), req)
}

// cursor is the supervisor's latest sequence.
func cursor(t *testing.T, h *liveHarness, id string) uint64 {
	t.Helper()
	rec := httptest.NewRecorder()
	h.live.sup.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/sessions/"+id+"/snapshot", nil))
	var snap providerprotocol.Snapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatal(err, rec.Body.String())
	}
	return snap.Cursor
}

// retainedEvent is one event the supervisor still replays.
type retainedEvent struct {
	sequence uint64
	event    providerprotocol.Event
}

// retained is what the supervisor would replay of a session from the start.
func (h *liveHarness) retained(t *testing.T, id string) []retainedEvent {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	cancel() // the handler writes the retained batch before it waits
	rec := httptest.NewRecorder()
	h.live.sup.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/events", nil).WithContext(ctx))
	var out []retainedEvent
	var next retainedEvent
	for line := range strings.SplitSeq(rec.Body.String(), "\n") {
		if value, ok := strings.CutPrefix(line, "id: "); ok {
			next = retainedEvent{sequence: must(strconv.ParseUint(value, 10, 64))}
		}
		if value, ok := strings.CutPrefix(line, "data: "); ok {
			if err := json.Unmarshal([]byte(value), &next.event); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(next.event.Properties), id) {
				out = append(out, next)
			}
		}
	}
	return out
}

// A prompt resolved only after the turn's idle edge was published and
// acknowledged and the headless watcher reconnected (re-delivering the
// still-pending prompt) must not reopen the finished turn: drain stays
// possible. The supervisor keeps the ask with its late resolution, so a
// consumer replaying from the start (an ocman restart) still has the prompt
// metadata.
func TestLateResolutionAfterIdleAndReconnect(t *testing.T) {
	h, id := lateResolution(t, "")
	if !drainIdle(t, h) {
		t.Fatal("the re-delivered prompt reopened the finished turn")
	}
	reconnectHeadless(t, h, id) // prunes
	var types []string
	for _, r := range h.retained(t, id) {
		types = append(types, r.event.Type)
	}
	if !slices.Contains(types, "permission.asked") || !slices.Contains(types, "permission.replied") {
		t.Fatalf("the late resolution lost its ask: %v", types)
	}
	if _, _, n := h.events.get(id); n != 1 {
		t.Fatalf("%d idle edges, want 1", n)
	}
}

const askedTurn = `{"direction":"stdin","message":{"type":"user"}}
{"direction":"stdout","message":{"type":"control_request","request_id":"r1","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"make"},"tool_use_id":"t1"}}}
{"direction":"stdin","message":{"type":"control_response","response":{"subtype":"success","request_id":"r1"}}}
{"direction":"stdout","message":{"type":"result","subtype":"success","is_error":false,"result":"done"}}
`

// A decision claude received during its turn must be recorded before the
// turn's idle edge. On a starved runner the record can lose to the result
// written right after the decision: the acknowledged idle edge then makes
// the supervisor keep the ask as a late resolution (pruneCut) and never drop
// the turn. Holding the record through the settle closes that race window on
// demand; the turn must still be dropped.
func TestRecordedPromptReplyCannotLoseToIdleEdge(t *testing.T) {
	h, got := promptHarness(t, writeFixture(t, askedTurn), func(h *liveHarness, e providerprotocol.Event) {
		if e.Type == "permission.asked" {
			var p platforms.LivePrompt
			_ = json.Unmarshal(e.Properties, &p)
			go func() {
				_ = h.adapter.RespondPermission(context.Background(), platforms.RespondPermissionRequest{SessionID: p["sessionID"].(string), PermissionID: p["id"].(string), Reply: "once"})
			}()
		}
	})
	var once atomic.Bool
	setHook(t, func(point, sid string) {
		if point != "recording" || !once.CompareAndSwap(false, true) {
			return
		}
		// Hold the record while the turn settles without it: an idle edge
		// published in this window is the record losing. The hold ends with
		// the first edge, or once the settle has clearly been held back.
		deadline := time.Now().Add(500 * time.Millisecond)
		for time.Now().Before(deadline) {
			if _, _, n := h.events.get(sid); n > 0 {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		time.Sleep(150 * time.Millisecond) // an acknowledgment of that edge lands
	})
	id := h.create(t)
	h.turn(t, id, 1)
	waitFor(t, "turn dropped after acknowledgment", func() bool { return len(h.retained(t, id)) == 0 })
	if n := len(got.props("permission.replied")); n != 1 {
		t.Fatalf("replied = %d, want 1", n)
	}
	if pending, _ := h.adapter.ListPermissions(t.Context(), id); len(pending) != 0 {
		t.Fatalf("prompt still pending: %+v", pending)
	}
	if s, _, n := h.events.get(id); n != 1 || s != db.StatusDone {
		t.Fatalf("status=%s idles=%d, want exactly one idle edge", s, n)
	}
}

// lateResolution runs turn A to the state TestLateResolutionAfterIdleAndReconnect
// describes: A's idle edge published and acknowledged, the watcher
// reconnected, then A's prompt resolved. Claude's own prompts resolve before
// the idle edge, so the prompt is published directly. A non-empty next
// replaces the fixture for the following child.
func lateResolution(t *testing.T, next string) (*liveHarness, string) {
	t.Helper()
	fixturePath := writeFixture(t, oneTurn)
	h, got := promptHarness(t, fixturePath, nil)
	id := h.create(t)
	publish := func(typ string, props map[string]any) {
		if err := h.live.sup.Publish(providersupervisor.PromptEvent(typ, props), nil); err != nil {
			t.Error(err)
		}
	}
	var once sync.Once
	setHook(t, func(point, sid string) {
		if point == "settle" && sid == id {
			once.Do(func() {
				publish("permission.asked", map[string]any{"sessionID": id, "id": "late", "permission": "bash", "patterns": []string{"make"}})
			})
		}
	})
	h.turn(t, id, 1)
	waitFor(t, "child gone", func() bool { return h.procs() == 0 })
	if next != "" {
		if err := os.WriteFile(fixturePath, []byte(next), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// The watcher acknowledges the idle edge; acknowledging it again here
	// makes that ordering certain.
	var idle uint64
	for _, r := range h.retained(t, id) {
		if r.event.Type == "session.idle" {
			idle = r.sequence
		}
	}
	ack := httptest.NewRecorder()
	h.live.sup.ServeHTTP(ack, httptest.NewRequest(http.MethodPost, "/sessions/"+id+"/ack", strings.NewReader(fmt.Sprintf(`{"sequence":%d}`, idle))))
	if ack.Code != http.StatusNoContent {
		t.Fatalf("ack = %d %s", ack.Code, ack.Body.String())
	}
	reconnectHeadless(t, h, id)
	publish("permission.replied", map[string]any{"sessionID": id, "requestID": "late", "reply": "once"})
	waitFor(t, "resolution recorded", func() bool { return len(got.props("permission.replied")) == 1 })
	waitFor(t, "supervisor released", func() bool { return !h.supervisorActive(id) })
	return h, id
}
