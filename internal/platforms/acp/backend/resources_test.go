package acpbackend

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/ocman/ocman/internal/db"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	antigravityhistory "github.com/ocman/ocman/internal/platforms/antigravity/history"
	"github.com/ocman/ocman/internal/providerprotocol"
)

func residentClient(b *backend, s *session) *acpexec.Client {
	b.mu.Lock()
	defer b.mu.Unlock()
	return s.client
}

func waitClosed(t *testing.T, c *acpexec.Client) {
	t.Helper()
	select {
	case <-c.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("reaped agy child is still connected")
	}
}

// Each session owns an agy child. Idle children must not accumulate; the
// native binding stays, so the next send resumes the conversation.
func TestIdleClientIsReapedAndResumedOnNextSend(t *testing.T) {
	b, _ := lagSession(t)
	s := b.get(fakeID)
	settleTurn(t, b, "one")
	c := residentClient(b, s)
	if c == nil {
		t.Fatal("no resident child after a turn")
	}
	b.reapClients(time.Now())
	if residentClient(b, s) != c {
		t.Fatal("reaped a child that was not idle long enough")
	}
	b.reapClients(time.Now().Add(clientIdleTimeout + time.Second))
	waitClosed(t, c)
	if residentClient(b, s) != nil {
		t.Fatal("reaped child is still bound to its session")
	}
	resumed := filepath.Join(s.dir, "resumed")
	_ = os.Remove(resumed)
	settleTurn(t, b, "two")
	if _, err := os.Stat(resumed); err != nil {
		t.Fatalf("next send did not resume the native session: %v", err)
	}
}

func TestReaperKeepsChildWithActiveTurn(t *testing.T) {
	b, _ := lagSession(t)
	s := b.get(fakeID)
	call(t, b, http.MethodPost, "/sessions/"+fakeID+"/send", `{"Message":"abort"}`, 204, nil)
	waitChunks(t, b)
	c := residentClient(b, s)
	b.reapClients(time.Now().Add(24 * time.Hour))
	select {
	case <-c.Done():
		t.Fatal("reaped the child of an active turn")
	default:
	}
	if residentClient(b, s) != c {
		t.Fatal("unbound the child of an active turn")
	}
	call(t, b, http.MethodPost, "/sessions/"+fakeID+"/abort", `{}`, 204, nil)
	waitStatus(t, b, db.StatusInterrupted)
}

func TestReaperCapsResidentChildren(t *testing.T) {
	opts := testOptions(t)
	installFakeAgent(t, opts)
	b, stop := testBackend(t, opts)
	t.Cleanup(stop)
	now := time.Now()
	var sessions []*session
	for i := range maxResidentClients + 2 {
		s := &session{id: uuid.NewString(), dir: opts.Dir, status: db.StatusDone}
		c, err := b.launch(t.Context(), s)
		if err != nil {
			t.Fatal(err)
		}
		s.client, s.used = c, now.Add(time.Duration(i)*time.Second)
		b.sessions[s.id] = s
		sessions = append(sessions, s)
	}
	b.reapClients(now.Add(time.Minute))
	for i, s := range sessions {
		if c := residentClient(b, s); (i < 2) != (c == nil) {
			t.Fatalf("session %d resident = %v; want only the %d most recently used", i, c != nil, maxResidentClients)
		}
	}
}

func retainsIdle(t *testing.T, b *backend) bool {
	t.Helper()
	return slices.ContainsFunc(replay(t, b), func(ev providerprotocol.Event) bool { return ev.Type == "session.idle" })
}

// The headless watcher retries a refused acknowledgment only on reconnect, so
// the backend completes it once the retained turn releases.
func TestRefusedAcknowledgmentCompletesWhenHistoryConfirms(t *testing.T) {
	b, history := lagSession(t)
	settleTurn(t, b, "one")
	ackCursor(t, b, http.StatusConflict)
	native := nativeTranscript("one", "first second")
	history.snapshot.Store(native)
	data, err := json.Marshal(HistoryConfirmation(native))
	if err != nil {
		t.Fatal(err)
	}
	call(t, b, http.MethodPost, "/sessions/"+fakeID+"/history-confirmed", string(data), 204, nil)
	if retainsIdle(t, b) {
		t.Fatal("released turn's acknowledged idle is still retained")
	}
}

func TestRefusedAcknowledgmentCompletesWhenSweepReleases(t *testing.T) {
	b, _ := lagSession(t)
	call(t, b, http.MethodPost, "/sessions/"+fakeID+"/send", `{"Message":"rpc-error"}`, 204, nil)
	waitStatus(t, b, db.StatusError)
	ackCursor(t, b, http.StatusConflict)
	expireRetained(b)
	b.sweepRetained(t.Context())
	b.maintain(t.Context(), time.Now())
	if retainsIdle(t, b) {
		t.Fatal("swept turn's acknowledged idle is still retained")
	}
}

// A continuation chunk costs its own size, not the size of the message so far.
func TestStreamContinuationDoesNotCopyPrefix(t *testing.T) {
	b, s := testInteractionTurn(t)
	s.turn.prefix = "live"
	if err := b.publishUser(s, s.turn, "question"); err != nil {
		t.Fatal(err)
	}
	id := "one"
	if err := b.chunk(s, s.turn, "text", strings.Repeat("a", maxTextBytes/2), &id); err != nil {
		t.Fatal(err)
	}
	const chunks = 64
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	for range chunks {
		if err := b.chunk(s, s.turn, "text", "0123456789abcdef", &id); err != nil {
			t.Fatal(err)
		}
	}
	runtime.ReadMemStats(&after)
	if got := after.TotalAlloc - before.TotalAlloc; got > 8<<20 {
		t.Fatalf("%d continuation chunks allocated %d bytes", chunks, got)
	}
	b.mu.Lock()
	text := s.view[len(s.view)-1].text
	b.mu.Unlock()
	if want := strings.Repeat("a", maxTextBytes/2) + strings.Repeat("0123456789abcdef", chunks); text != want {
		t.Fatalf("streamed text has %d bytes, want %d", len(text), len(want))
	}
}

func snapshotBody(t *testing.T, b *backend) []byte {
	t.Helper()
	w := httptest.NewRecorder()
	b.serveHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/sessions/"+fakeID+"/snapshot", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("snapshot: %d", w.Code)
	}
	return w.Body.Bytes()
}

// A snapshot's cursor covers every retained turn, so it must carry all of
// them: a turn it left out would stay invisible to a fresh reader until
// released. A live turn that would push retained and live views past what the
// adapter decodes is refused instead.
func TestSnapshotCarriesEveryRetainedTurnWithinAdapterDecodeLimit(t *testing.T) {
	escaped := strings.Repeat("<", maxTextBytes-1) // six bytes each once JSON-encoded
	retain := func(s *session) {
		// About 21 MiB encoded, within the budget admission enforces.
		for i, text := range []string{escaped, escaped, escaped, escaped[:maxTextBytes/2]} {
			s.retained = append(s.retained, settledTurn{prefix: fmt.Sprint(i), view: []messageView{
				{id: fmt.Sprintf("agy-live-%d:user", i), role: "user", text: text, created: 1}}})
		}
	}
	complete := func(t *testing.T, b *backend, want ...string) {
		t.Helper()
		w := snapshotBody(t, b)
		if len(w) > 32<<20 {
			t.Fatalf("snapshot encodes to %d bytes", len(w))
		}
		var snapshot providerprotocol.Snapshot
		if err := json.Unmarshal(w, &snapshot); err != nil {
			t.Fatal(err)
		}
		ids := map[string]bool{}
		for _, ev := range snapshot.Events {
			var props struct{ Info struct{ ID string } }
			if json.Unmarshal(ev.Properties, &props) == nil {
				ids[props.Info.ID] = true
			}
		}
		for _, id := range append(want, "agy-live-0:user", "agy-live-1:user", "agy-live-2:user", "agy-live-3:user") {
			if !ids[id] {
				t.Fatalf("snapshot omits %s: %v", id, ids)
			}
		}
	}
	t.Run("prompt", func(t *testing.T) {
		b, s := testInteractionTurn(t)
		s.turn.prefix = "agy-live-now"
		retain(s)
		if err := b.publishUser(s, s.turn, escaped); err == nil {
			t.Fatal("accepted a prompt past the snapshot budget")
		}
		complete(t, b)
	})
	t.Run("stream", func(t *testing.T) {
		b, s := testInteractionTurn(t)
		s.turn.prefix = "agy-live-now"
		retain(s)
		if err := b.publishUser(s, s.turn, "question"); err != nil {
			t.Fatal(err)
		}
		id := "one"
		// Both chunks stay within the turn's own streaming limit.
		if err := b.chunk(s, s.turn, "text", escaped[:maxTextBytes/4], &id); err != nil {
			t.Fatal(err)
		}
		if err := b.chunk(s, s.turn, "text", escaped[:maxTextBytes/2], &id); err == nil {
			t.Fatal("accepted a chunk past the snapshot budget")
		}
		complete(t, b, "agy-live-now:user", "agy-live-now:1")
	})
}

type closeRecorder struct{ closed atomic.Int32 }

func (c *closeRecorder) Close() error { c.closed.Add(1); return nil }

// The shared fixture shortens these waits; production must keep them.
func TestOpenUsesProductionHistoryTimings(t *testing.T) {
	b, lock, err := open(t.Context(), testOptions(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { b.stop(); _ = lock.Close() }()
	want := historyTimings{baseline: 2 * time.Second, baselineRead: 600 * time.Millisecond, baselineRetry: 100 * time.Millisecond,
		settle: time.Second, settleRetry: 80 * time.Millisecond, confirmQuiet: 250 * time.Millisecond, confirmRetry: time.Second}
	if b.timings != want {
		t.Fatalf("timings = %+v, want %+v", b.timings, want)
	}
}

// Stopping removes the history index's private summary copy, but only once
// no worker can still read through it.
func TestStopClosesHistoryIndexAfterWorkersJoin(t *testing.T) {
	opts := testOptions(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	b, lock, err := open(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Close() }()
	if _, ok := b.index.(*antigravityhistory.Index); !ok {
		t.Fatalf("backend does not own its history index: %T", b.index)
	}
	index := &closeRecorder{}
	b.index = index
	if !b.enter() {
		t.Fatal("backend refused work")
	}
	stopped := make(chan struct{})
	go func() { b.stop(); close(stopped) }()
	time.Sleep(50 * time.Millisecond)
	if index.closed.Load() != 0 {
		t.Fatal("closed the history index while a worker still ran")
	}
	b.work.Done()
	<-stopped
	if got := index.closed.Load(); got != 1 {
		t.Fatalf("history index closed %d times", got)
	}
}
