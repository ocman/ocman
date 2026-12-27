package backend

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/providersupervisor"
)

// beginTestTurn admits a turn the test settles itself through run.
func beginTestTurn(t *testing.T, b *backend, s *session, prefix string) *turn {
	t.Helper()
	tr := &turn{returned: make(chan struct{}), prefix: prefix, baseline: baseline{known: true}}
	tr.ctx, tr.cancel = context.WithCancel(b.ctx)
	if err := b.sup.BeginTurn(s.id, func() {
		b.mu.Lock()
		s.turn, s.status, s.view = tr, db.StatusBusy, nil
		b.mu.Unlock()
	}); err != nil {
		t.Fatal(err)
	}
	return tr
}

// runUnsent settles tr as a turn aborted before its prompt reached agy, on a
// worker the backend waits for when it stops.
func runUnsent(b *backend, s *session, tr *turn) <-chan struct{} {
	tr.cancel()
	done := make(chan struct{})
	b.work.Add(1)
	go func() {
		defer b.work.Done()
		defer close(done)
		b.run(nil, s, tr, "never sent")
	}()
	return done
}

func fastSettleRetry(t *testing.T) {
	t.Helper()
	saved := settleRetry
	settleRetry = retryPolicy{base: 5 * time.Millisecond, max: 20 * time.Millisecond, escalate: 50 * time.Millisecond}
	t.Cleanup(func() { settleRetry = saved })
}

// A turn aborted before its prompt was sent settles exactly once and releases
// the session.
func TestUnsentTurnSettlesOnce(t *testing.T) {
	b, _ := lagSession(t)
	s := b.get(fakeID)
	tr := beginTestTurn(t, b, s, "agy-live-unsent")
	select {
	case <-runUnsent(b, s, tr):
	case <-time.After(5 * time.Second):
		t.Fatal("the turn did not settle")
	}
	if got := b.lifecycle(s).Status; got != db.StatusInterrupted || b.sup.Active(fakeID) {
		t.Fatalf("status %s, active %v after settlement", got, b.sup.Active(fakeID))
	}
	idles := 0
	for _, ev := range replay(t, b) {
		if ev.Type == "session.idle" {
			idles++
		}
	}
	if idles != 1 {
		t.Fatalf("published %d idle edges, want 1", idles)
	}
}

// A settlement the supervisor keeps refusing surfaces a session error, once, and
// never a false idle or a non-busy status while the turn is owned.
func TestSustainedSettlementFailureSurfacesSessionError(t *testing.T) {
	fastSettleRetry(t)
	b, _ := lagSession(t)
	logs := captureLogs(t)
	s := b.get(fakeID)
	// Every event naming this turn's messages exceeds the event size limit.
	tr := beginTestTurn(t, b, s, "agy-live-"+strings.Repeat("x", providerprotocol.MaxEventBytes))
	done := runUnsent(b, s, tr)
	waitSettlementStuck(t, b)
	time.Sleep(100 * time.Millisecond) // several more retries
	select {
	case <-done:
		t.Fatal("settlement gave up while the turn was still unsettled")
	default:
	}
	// The warning is live only. The unsettled turn still owns the session.
	if b.lifecycle(s).Status != db.StatusBusy || !b.sup.Active(fakeID) {
		t.Fatal("a failed settlement released its turn's busy status")
	}
	errorsPublished := 0
	for _, ev := range replay(t, b) {
		switch ev.Type {
		case "session.idle":
			t.Fatalf("published idle for an unsettled turn: %s", ev.Properties)
		case "session.error":
			errorsPublished++
		}
	}
	if errorsPublished != 0 {
		t.Fatalf("published %d session errors, want none", errorsPublished)
	}
	if n := logs.count(); n > 2 {
		t.Fatalf("logged %d settlement failures, want at most the first and the escalation", n)
	}
}

// Prompts whose cancellation cannot be published are retried with backoff and
// escalated instead of logged on every pass.
func TestUnpersistableCancellationEscalates(t *testing.T) {
	fastSettleRetry(t)
	b, s := testInteractionTurn(t)
	logs := captureLogs(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	id := "question-" + strings.Repeat("x", providerprotocol.MaxEventBytes)
	inter := &interaction{id: id, kind: "question", session: fakeID, turn: s.turn, response: make(chan any, 1), ctx: ctx}
	inter.prompt = &providersupervisor.Prompt{ID: id, SessionID: fakeID, Question: true, Meta: inter}
	b.prompts.Put(inter.prompt)
	finished := make(chan bool, 1)
	b.work.Add(1)
	go func() {
		defer b.work.Done()
		finished <- b.finishInteractions(s.turn)
	}()
	waitSettlementStuck(t, b)
	time.Sleep(100 * time.Millisecond)
	if len(finished) != 0 {
		t.Fatal("turn settled with an unresolved prompt")
	}
	if n := logs.count(); n > 2 {
		t.Fatalf("logged %d cancellation failures, want at most the first and the escalation", n)
	}
}

func waitSettlementStuck(t *testing.T, b *backend) {
	t.Helper()
	s := b.get(fakeID)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		b.mu.Lock()
		stuck := s.stuckNotice() != nil
		b.mu.Unlock()
		if stuck {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("settlement never escalated")
}

type logCounter struct {
	slog.Handler
	n *atomic.Int32
}

func (h logCounter) Handle(_ context.Context, r slog.Record) error {
	if r.Level >= slog.LevelWarn {
		h.n.Add(1)
	}
	return nil
}

func (h logCounter) count() int { return int(h.n.Load()) }

var logMu sync.Mutex

// captureLogs counts warnings and errors logged while the test runs.
func captureLogs(t *testing.T) logCounter {
	t.Helper()
	logMu.Lock()
	saved := slog.Default()
	h := logCounter{Handler: slog.DiscardHandler, n: &atomic.Int32{}}
	slog.SetDefault(slog.New(h))
	t.Cleanup(func() {
		slog.SetDefault(saved)
		logMu.Unlock()
	})
	return h
}
