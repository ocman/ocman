package backend

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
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

func spoolHolds(t *testing.T, b *backend, needle string) bool {
	t.Helper()
	hash := sha256.Sum256([]byte(fakeID))
	data, err := os.ReadFile(filepath.Join(b.opts.Spool, hex.EncodeToString(hash[:])+".jsonl"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return strings.Contains(string(data), needle)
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
	if spoolHolds(t, b, `"session.idle"`) {
		t.Fatal("released turn's acknowledged idle is still pinned in the spool")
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
	if spoolHolds(t, b, `"session.idle"`) {
		t.Fatal("swept turn's acknowledged idle is still pinned in the spool")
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

// Retained views must not grow a snapshot past what the adapter decodes.
func TestSnapshotStaysWithinAdapterDecodeLimit(t *testing.T) {
	b, s := testInteractionTurn(t)
	escaped := strings.Repeat("<", maxTextBytes-1) // six bytes each once JSON-encoded
	for i := range maxRetainedTurns {
		s.retained = append(s.retained, settledTurn{prefix: fmt.Sprint(i), view: []messageView{
			{id: fmt.Sprintf("agy-live-%d:user", i), role: "user", text: escaped, created: 1}}})
	}
	s.view = []messageView{{id: "agy-live-now:user", role: "user", text: escaped, created: 1}}
	var snapshot providerprotocol.Snapshot
	w := snapshotBody(t, b)
	if len(w) > 32<<20 {
		t.Fatalf("snapshot encodes to %d bytes", len(w))
	}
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
	last := fmt.Sprintf("agy-live-%d:user", maxRetainedTurns-1)
	if !ids["agy-live-now:user"] || !ids[last] || ids["agy-live-0:user"] {
		t.Fatalf("snapshot must keep the live and newest retained views, dropping the oldest: %v", ids)
	}
}

type closeRecorder struct{ closed atomic.Int32 }

func (c *closeRecorder) Close() error { c.closed.Add(1); return nil }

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
