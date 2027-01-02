package pluginsmod

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessionfailure"
	"github.com/ocman/ocman/internal/state"
)

// sweepWorld is what outlives an ocman restart: the providers' sessions, their
// stored history and state.db. Every read a check makes of a session counts.
type sweepWorld struct {
	platforms.Platform
	t         *testing.T
	store     *state.DB
	sessions  map[string]*sweepSession
	active    map[string]string // public session to active execution
	failures  map[string][]sessionfailure.Failure
	continued bool // the quota fallback still holds the turn
	storedErr error
	reads     map[string]int
	onRead    func()
}

type sweepSession struct {
	status   db.SessionStatus
	messages []db.Message
	parts    []db.Part
	version  int   // zero when this machine stores no history for it
	at       int64 // newest stored activity
}

var longAgo = time.Now().Add(-10 * 24 * time.Hour).UnixMilli()

func newSweepWorld(t *testing.T) *sweepWorld {
	return &sweepWorld{t: t, store: openStore(t), sessions: map[string]*sweepSession{}, active: map[string]string{},
		failures: map[string][]sessionfailure.Failure{}, reads: map[string]int{}}
}

func (w *sweepWorld) SessionLifecycle(_ context.Context, id string) (*platforms.SessionLifecycle, error) {
	w.reads[id]++
	s := w.sessions[id]
	l := &platforms.SessionLifecycle{Status: s.status}
	if n := len(s.messages); n > 0 {
		var data db.MessageData
		_ = json.Unmarshal(s.messages[n-1].Data, &data)
		l.LatestMessageID, l.LatestMessageRole = s.messages[n-1].ID, data.Role
	}
	return l, nil
}

func (w *sweepWorld) Session(_ context.Context, id string, _, _ int) (*platforms.SessionDetail, error) {
	w.reads[id]++
	s := w.sessions[id]
	detail := &platforms.SessionDetail{Session: &db.Session{Status: s.status, TimeUpdated: s.at}, Messages: s.messages, Parts: s.parts}
	if w.onRead != nil {
		w.onRead()
	}
	return detail, nil
}

// add links a session whose only turn ended long ago. An empty text is a turn
// the user stopped, which leaves no receipt.
func (w *sweepWorld) add(id, text string) *sweepSession {
	w.t.Helper()
	s := &sweepSession{status: db.StatusDone}
	w.sessions[id] = s
	s.turn(w.t, "m1", text)
	if err := NewStore(w.store).LinkPluginSession(w.t.Context(), "platform", id, "plugin"); err != nil {
		w.t.Fatal(err)
	}
	w.age()
	return s
}

// turn stores one ended turn, as a history import does.
func (s *sweepSession) turn(t *testing.T, id, text string) {
	t.Helper()
	at := longAgo + int64(len(s.messages))
	message := db.Message{ID: id, TimeCreated: at, Data: json.RawMessage(`{"role":"assistant","finish":"stop"}`)}
	if text == "" {
		message.Data = json.RawMessage(`{"role":"assistant","error":{"name":"MessageAbortedError"}}`)
	} else {
		s.parts = append(s.parts, db.Part{MessageID: id, Data: mustPartText(t, text)})
	}
	s.messages = append(s.messages, message)
	s.version++
	s.at = at
}

// age moves every link and receipt out of the recent window.
func (w *sweepWorld) age() {
	w.t.Helper()
	if _, err := w.store.SQL().Exec(`UPDATE plugin_session SET created_at=1; UPDATE plugin_session_outbox SET status='done',created_at=1,updated_at=1`); err != nil {
		w.t.Fatal(err)
	}
}

// start is a fresh ocman process over the same stores.
func (w *sweepWorld) start() *Module {
	resolve := func(id string) string {
		if a := w.active[id]; a != "" {
			return a
		}
		return id
	}
	return NewModule(Deps{Store: w.store,
		Adapter: func(context.Context, string, string) (platforms.Platform, bool) { return w, true },
		Binding: func(_ context.Context, platform, id string) (SessionBinding, error) {
			return SessionBinding{PublicPlatform: platform, PublicSession: id, Platform: platform, Session: resolve(id)}, nil
		},
		Continuation: func(context.Context, string, string, db.Message) (bool, bool) { return w.continued, false },
		TurnFailures: func(_ context.Context, _, id string, _ int64) ([]sessionfailure.Failure, error) {
			return w.failures[id], nil
		},
		StoredSessions: func(_ context.Context, keys []SessionKey) (map[SessionKey]StoredSession, error) {
			if w.storedErr != nil {
				return nil, w.storedErr
			}
			stored := map[SessionKey]StoredSession{}
			for _, key := range keys {
				id := resolve(key.Session)
				if s := w.sessions[id]; s.version > 0 {
					stored[key] = StoredSession{Session: id, Version: fmt.Sprint(id, s.version, len(w.failures[id])), At: s.at}
				}
			}
			return stored, nil
		}})
}

func (w *sweepWorld) sweep(m *Module) map[string]int {
	w.reads = map[string]int{}
	m.ReconcileSessionCompletions(w.t.Context())
	return w.reads
}

func TestRestartDoesNotReadSettledSessions(t *testing.T) {
	w := newSweepWorld(t)
	w.add("answered", "answer")
	w.add("stopped", "") // no receipt, so each check also reads its transcript
	m := w.start()
	if reads := w.sweep(m); reads["answered"] == 0 || reads["stopped"] != 2 {
		t.Fatalf("first sweep read %v", reads)
	}
	wantTurns(t, m, "answered:m1|answer|")
	w.age()
	m = w.start()
	if reads := w.sweep(m); len(reads) != 0 {
		t.Fatalf("full sweep after a restart read settled sessions: %v", reads)
	}
	m.lastFullSessionSweep = time.Now().Add(-fullSessionSweepInterval)
	if reads := w.sweep(m); len(reads) != 0 {
		t.Fatalf("periodic full sweep read settled sessions: %v", reads)
	}
}

// A turn that ends while ocman is down is delivered once, however old its
// session is and whatever earlier sweeps proved about it.
func TestSweepFindsOwedCompletions(t *testing.T) {
	for _, tc := range []struct {
		name string
		text string // the turn earlier sweeps saw
		// owe changes the world while ocman is down, or between two sweeps.
		owe  func(w *sweepWorld, s *sweepSession)
		want []string
	}{
		{"old session with a receipt", "first", func(w *sweepWorld, s *sweepSession) {
			s.turn(w.t, "m2", "second")
		}, []string{"ses:m1|first|", "ses:m2|second|"}},
		{"old session without any receipt", "", func(w *sweepWorld, s *sweepSession) {
			s.turn(w.t, "m2", "second")
		}, []string{"ses:m2|second|"}},
		{"switched conversation", "first", func(w *sweepWorld, _ *sweepSession) {
			next := &sweepSession{status: db.StatusDone}
			next.turn(w.t, "m1", "switched")
			w.sessions["next"], w.active["ses"] = next, "next"
		}, []string{"ses:m1|first|", "next:m1|switched|"}},
		{"turn that failed with a stored message", "first", func(_ *sweepWorld, s *sweepSession) {
			now := time.Now().UnixMilli()
			s.status = db.StatusError
			s.messages = append(s.messages, db.Message{ID: "m2", TimeCreated: now, Data: json.RawMessage(outOfCredits)})
			s.version++
			s.at = now
		}, []string{"ses:m1|first|", "ses:m2||out of credits"}},
		{"failure recorded beside an imported prompt", "first", func(w *sweepWorld, s *sweepSession) {
			at := time.Now().Add(-time.Minute).UnixMilli()
			s.messages = append(s.messages, db.Message{ID: "p2", TimeCreated: at, Data: json.RawMessage(`{"role":"user"}`)})
			s.version++
			w.sweep(w.start()) // the prompt alone owes nothing yet
			w.failures["ses"] = []sessionfailure.Failure{{Message: "model not found", OccurredAt: at}}
		}, []string{"ses:m1|first|", "ses:p2||model not found"}},
	} {
		for _, late := range []bool{false, true} {
			name := tc.name + " while down"
			if late {
				name = tc.name + " imported after the sweep"
			}
			t.Run(name, func(t *testing.T) {
				w := newSweepWorld(t)
				s := w.add("ses", tc.text)
				w.sweep(w.start())
				w.age()
				m := w.start()
				if late {
					// The restart's full sweep runs before the import.
					w.sweep(m)
				}
				tc.owe(w, s)
				w.sweep(m)
				wantTurns(t, m, tc.want...)
				w.age()
				m = w.start()
				w.sweep(m)
				w.sweep(m)
				wantTurns(t, m, tc.want...)
			})
		}
	}
}

// Only a check that proved nothing was owed may be skipped. Everything else is
// checked again on a full sweep, with no stored change to point at it.
func TestFullSweepRepeatsUnprovenChecks(t *testing.T) {
	for _, tc := range []struct {
		name           string
		before, settle func(w *sweepWorld, s *sweepSession)
	}{
		{"turn was running", func(_ *sweepWorld, s *sweepSession) { s.status = db.StatusBusy },
			func(_ *sweepWorld, s *sweepSession) { s.status = db.StatusDone }},
		{"turn was held for another model", func(w *sweepWorld, _ *sweepSession) { w.continued = true },
			func(w *sweepWorld, _ *sweepSession) { w.continued = false }},
		{"history is not stored here", func(_ *sweepWorld, s *sweepSession) { s.version, s.status = 0, db.StatusBusy },
			func(_ *sweepWorld, s *sweepSession) { s.status = db.StatusDone }},
		{"time of the last activity is unknown", func(_ *sweepWorld, s *sweepSession) { s.at, s.parts = 0, nil },
			func(w *sweepWorld, s *sweepSession) {
				s.parts = []db.Part{{MessageID: "m1", Data: mustPartText(w.t, "answer")}}
			}},
		{"last activity is recent", func(_ *sweepWorld, s *sweepSession) { s.at, s.parts = time.Now().UnixMilli(), nil },
			func(w *sweepWorld, s *sweepSession) {
				s.parts = []db.Part{{MessageID: "m1", Data: mustPartText(w.t, "answer")}}
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newSweepWorld(t)
			s := w.add("ses", "answer")
			tc.before(w, s)
			w.sweep(w.start())
			wantTurns(t, w.start())
			tc.settle(w, s)
			m := w.start()
			w.sweep(m)
			wantTurns(t, m, "ses:m1|answer|")
		})
	}
}

// Without stored versions no sweep can tell which sessions changed, so each one
// checks every session, not only the full one after a start.
func TestSweepChecksEverySessionWhenStoredHistoryIsUnreadable(t *testing.T) {
	w := newSweepWorld(t)
	s := w.add("ses", "answer")
	w.sweep(w.start())
	w.age()
	m := w.start()
	w.storedErr = errors.New("history unavailable")
	if reads := w.sweep(m); reads["ses"] == 0 {
		t.Fatal("full sweep skipped a session without knowing its stored version")
	}
	s.turn(t, "m2", "second")
	w.sweep(m)
	wantTurns(t, m, "ses:m1|answer|", "ses:m2|second|")
	w.age()
	w.storedErr = nil
	w.sweep(m)
	if reads := w.sweep(m); len(reads) != 0 {
		t.Fatalf("read settled sessions once versions were readable again: %v", reads)
	}
}

// A provider can still report a turn as running after its end was imported, and
// clear that without an idle edge or another stored change.
func TestSweepRetriesChangedSessionStillReportedRunning(t *testing.T) {
	w := newSweepWorld(t)
	s := w.add("ses", "first")
	w.sweep(w.start())
	w.age()
	m := w.start()
	w.sweep(m)
	s.status = db.StatusBusy
	// Every change restarts the retries, so a long turn cannot use them up
	// before its end is stored.
	for i := 2; i < 4+maxSessionFastRetries; i++ {
		s.turn(t, fmt.Sprint("m", i), fmt.Sprint("turn ", i))
		w.sweep(m)
	}
	for range maxSessionFastRetries - 1 {
		if reads := w.sweep(m); reads["ses"] == 0 {
			t.Fatal("gave up on a running session before its retries were used")
		}
	}
	wantTurns(t, m, "ses:m1|first|")
	s.status = db.StatusDone
	w.sweep(m)
	wantTurns(t, m, "ses:m1|first|", "ses:m6|turn 6|")

	// One that stays running leaves the frequent path until a full sweep.
	w.age()
	s.status = db.StatusBusy
	s.turn(t, "m7", "turn 7")
	for range 1 + maxSessionFastRetries {
		w.sweep(m)
	}
	if reads := w.sweep(m); len(reads) != 0 {
		t.Fatalf("kept reading a running session without a stored change: %v", reads)
	}
}

// An import that lands while a check runs must not count as checked.
func TestChangeDuringSweepIsCheckedAgain(t *testing.T) {
	w := newSweepWorld(t)
	s := w.add("ses", "")
	w.onRead = func() { w.onRead = nil; s.turn(t, "m2", "second") }
	m := w.start()
	w.sweep(m)
	wantTurns(t, m)
	w.sweep(m)
	wantTurns(t, m, "ses:m2|second|")
}

// Sweep reads and the receipt lookup use the committed pool, so a long write
// does not stop them.
func TestSweepReadsDoNotWaitForWriter(t *testing.T) {
	w := newSweepWorld(t)
	w.add("ses", "answer")
	store := NewStore(w.store)
	tx, err := w.store.SQL().BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if sessions, err := store.linkedSessions(ctx, 0); err != nil || len(sessions) != 1 {
		t.Fatalf("linked sessions: %+v %v", sessions, err)
	}
	if _, err := store.HasPluginSessionCompletion(ctx, "plugin", "ses:m1"); err != nil {
		t.Fatalf("receipt lookup: %v", err)
	}
	if _, linked, err := store.GetPluginSessionPlugin(ctx, "platform", "ses"); err != nil || !linked {
		t.Fatalf("owner lookup: %v %v", linked, err)
	}
}
