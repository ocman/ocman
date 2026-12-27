package notifications

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
)

func TestRemoveClearsDeliveriesWithForeignKeysOff(t *testing.T) {
	m := fixture(t)
	ctx := t.Context()
	sub := subscription(t)
	if _, err := m.store.db.Exec(`PRAGMA foreign_keys=OFF`); err != nil {
		t.Fatal(err)
	}
	if err := m.store.save(ctx, sub); err != nil {
		t.Fatal(err)
	}
	if err := m.store.enqueue(ctx, Candidate{Key: "old-alert"}); err != nil {
		t.Fatal(err)
	}
	if err := m.store.remove(ctx, sub.Endpoint); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := m.store.db.QueryRow(`SELECT count(*) FROM push_delivery`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatal("orphan deliveries retained with foreign keys off")
	}
	if err := m.store.save(ctx, sub); err != nil {
		t.Fatal(err)
	}
	rows, err := m.store.due(ctx)
	if err != nil || len(rows) != 0 {
		t.Fatal("registration revived old alerts")
	}
}

func TestRemoveRollsBackWhenSubscriptionDeleteFails(t *testing.T) {
	m := fixture(t)
	ctx := t.Context()
	sub := subscription(t)
	if err := m.store.save(ctx, sub); err != nil {
		t.Fatal(err)
	}
	if err := m.store.enqueue(ctx, Candidate{Key: "owed"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.store.db.Exec(`CREATE TRIGGER reject_unsubscribe BEFORE DELETE ON push_subscription BEGIN SELECT RAISE(ABORT,'delete failed'); END`); err != nil {
		t.Fatal(err)
	}
	if err := m.store.remove(ctx, sub.Endpoint); err == nil {
		t.Fatal("subscription deletion failure hidden")
	}
	n, err := m.store.count(ctx)
	if err != nil || n != 1 {
		t.Fatal("failed removal deleted subscription")
	}
	rows, err := m.store.due(ctx)
	if err != nil || len(rows) != 1 {
		t.Fatal("failed removal lost owed alert")
	}
}

func TestSnapshotsContinueDuringStalledDelivery(t *testing.T) {
	m := fixture(t)
	sub := subscription(t)
	if err := m.store.save(t.Context(), sub); err != nil {
		t.Fatal(err)
	}
	pending := Candidate{Key: "pending"}
	if err := m.store.enqueue(t.Context(), pending); err != nil {
		t.Fatal(err)
	}
	var snapshots atomic.Int32
	m.d.Snapshot = func(context.Context) ([]Candidate, error) {
		snapshots.Add(1)
		return []Candidate{pending}, nil
	}
	entered := make(chan struct{})
	m.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		close(entered)
		<-r.Context().Done()
		return nil, r.Context().Err()
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); m.run(ctx, 10*time.Millisecond, 10*time.Millisecond) }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("delivery did not start")
	}
	time.Sleep(50 * time.Millisecond)
	if snapshots.Load() < 3 {
		t.Error("stalled delivery prevented snapshot observation")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("workers did not join on cancellation")
	}
}

func TestFailedInitialSnapshotRecoveryDoesNotReplayHistory(t *testing.T) {
	m := fixture(t)
	ctx := t.Context()
	if err := m.store.save(ctx, subscription(t)); err != nil {
		t.Fatal(err)
	}
	m.d.Snapshot = func(context.Context) ([]Candidate, error) { return nil, errors.New("read failed") }
	if err := m.tick(ctx); err == nil {
		t.Fatal("incomplete snapshot succeeded")
	}
	m.d.Snapshot = func(context.Context) ([]Candidate, error) { return []Candidate{{Key: "historical"}}, nil }
	if err := m.tick(ctx); err != nil {
		t.Fatal(err)
	}
	rows, err := m.store.due(ctx)
	if err != nil || len(rows) != 0 {
		t.Fatal("historical alert enqueued on recovery")
	}
}

func TestBaselineForgetsEarlierReads(t *testing.T) {
	m := fixture(t)
	ctx := t.Context()
	var calls []string
	m.d.Forget = func() { calls = append(calls, "forget") }
	m.d.Snapshot = func(context.Context) ([]Candidate, error) {
		calls = append(calls, "snapshot")
		return nil, nil
	}
	step := func(name string, run func() error, want ...string) {
		t.Helper()
		calls = nil
		if err := run(); err != nil || !slices.Equal(calls, want) {
			t.Errorf("%s = %v, %v, want %v", name, calls, err, want)
		}
	}
	step("no device", func() error { return m.tick(ctx) })
	step("first device", func() error { return m.activate(ctx, subscription(t)) }, "forget", "snapshot")
	step("ordinary check", func() error { return m.tick(ctx) }, "snapshot")
	read := m.d.Snapshot
	m.d.Snapshot = func(ctx context.Context) ([]Candidate, error) {
		_, _ = read(ctx)
		return nil, errors.New("owner offline")
	}
	calls = nil
	if err := m.tick(ctx); err == nil || !slices.Equal(calls, []string{"snapshot", "forget"}) {
		t.Errorf("failed check = %v, %v", calls, err)
	}
	m.d.Snapshot = read
	m.baseline = nil // After a restart.
	step("first check", func() error { return m.tick(ctx) }, "forget", "snapshot")
}

func TestSeenSessionDoesNotGetRetriedPush(t *testing.T) {
	m := fixture(t)
	ctx := t.Context()
	sub := subscription(t)
	sub.Endpoint = "https://web.push.apple.com/device"
	if err := m.store.save(ctx, sub); err != nil {
		t.Fatal(err)
	}
	var snapshot []Candidate
	m.d.Snapshot = func(context.Context) ([]Candidate, error) { return snapshot, nil }
	if err := m.tick(ctx); err != nil {
		t.Fatal(err)
	}
	snapshot = []Candidate{{Key: "ocman:owner:session:completed:message", Notification: Notification{Kind: "completed"}}}
	if err := m.tick(ctx); err != nil {
		t.Fatal(err)
	}
	calls := 0
	m.client.Transport = transport(func(*http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: http.NoBody}, nil
	})
	if err := m.deliver(ctx); err != nil || calls != 1 {
		t.Fatalf("initial unread push: calls=%d err=%v", calls, err)
	}
	if _, err := m.store.db.Exec(`UPDATE push_delivery SET next_at=0`); err != nil {
		t.Fatal(err)
	}
	readErr := errors.New("owner offline")
	m.d.Snapshot = func(context.Context) ([]Candidate, error) { return nil, readErr }
	if err := m.deliver(ctx); !errors.Is(err, readErr) || calls != 1 {
		t.Fatalf("retry without fresh state: calls=%d err=%v", calls, err)
	}
	snapshot = nil // The session was marked seen on another device before the retry.
	m.d.Snapshot = func(context.Context) ([]Candidate, error) { return snapshot, nil }
	if err := m.deliver(ctx); err != nil || calls != 1 {
		t.Fatalf("seen session push retried: calls=%d err=%v", calls, err)
	}
	if due, err := m.store.due(ctx); err != nil || len(due) != 0 {
		t.Fatalf("seen session still waiting to retry: due=%d err=%v", len(due), err)
	}
}

func TestDeliveryRechecksUniqueDueEventsAfterRestart(t *testing.T) {
	ctx := t.Context()
	path := statetest.Path(t, Schema)
	open := func() *state.DB {
		db, err := state.Open(path, Schema)
		if err != nil {
			t.Fatal(err)
		}
		return db
	}
	first := open()
	t.Cleanup(func() { _ = first.Close() })
	m := New(Deps{Store: first})
	sub := subscription(t)
	for _, endpoint := range []string{sub.Endpoint, "https://web.push.apple.com/device"} {
		sub.Endpoint = endpoint
		if err := m.store.save(ctx, sub); err != nil {
			t.Fatal(err)
		}
	}
	for _, key := range []string{"resolved", "unread", "backoff"} {
		if err := m.store.enqueue(ctx, Candidate{Key: key}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := first.SQL().Exec(`UPDATE push_delivery SET attempts=1, next_at=0;
		UPDATE push_delivery SET next_at=? WHERE event='backoff'`, time.Now().Add(time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := open()
	t.Cleanup(func() { _ = reopened.Close() })
	readErr := errors.New("owner read failed")
	checks, sends := 0, 0
	m = New(Deps{Store: reopened, Relevant: func(_ context.Context, due map[string]bool) (map[string]bool, error) {
		checks++
		if len(due) != 2 || !due["resolved"] || !due["unread"] {
			t.Fatalf("expected unique due keys only: %v", due)
		}
		if checks == 1 {
			return nil, readErr
		}
		return map[string]bool{"unread": true}, nil
	}})
	m.client.Transport = transport(func(*http.Request) (*http.Response, error) {
		sends++
		return &http.Response{StatusCode: http.StatusCreated, Body: http.NoBody}, nil
	})
	if err := m.deliver(ctx); !errors.Is(err, readErr) || sends != 0 {
		t.Fatalf("failed recheck: sends=%d err=%v", sends, err)
	}
	due, err := m.store.due(ctx)
	if err != nil || len(due) != 4 {
		t.Fatalf("failed read changed due deliveries: %v, %v", due, err)
	}
	for _, d := range due {
		if d.attempts != 1 {
			t.Fatalf("failed read consumed a delivery attempt: %+v", d)
		}
	}
	if err := m.deliver(ctx); err != nil || sends != 2 {
		t.Fatalf("only the unread retry should send to both devices: sends=%d err=%v", sends, err)
	}
	if err := m.deliver(ctx); err != nil || checks != 2 || sends != 2 {
		t.Fatalf("no due alerts: checks=%d sends=%d err=%v", checks, sends, err)
	}
}

func TestSubscriptionStatusReflectsServerRegistration(t *testing.T) {
	m := fixture(t)
	sub := subscription(t)
	ctx := t.Context()
	if err := m.store.save(ctx, sub); err != nil {
		t.Fatal(err)
	}
	for _, active := range []bool{true, false} {
		r := httptest.NewRequest(http.MethodPost, "https://ocman.test/api/notifications/subscription", strings.NewReader(`{"endpoint":"`+sub.Endpoint+`"}`))
		r.Header.Set("Origin", "https://ocman.test")
		w := httptest.NewRecorder()
		m.subscriptionStatus(w, r)
		if w.Code != http.StatusOK || strings.Contains(w.Body.String(), `"active":true`) != active {
			t.Fatalf("wrong registration status: %s", w.Body.String())
		}
		if err := m.store.remove(ctx, sub.Endpoint); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSubscriptionStatusRejectsInvalidAndFailedReads(t *testing.T) {
	m := fixture(t)
	for _, input := range []string{"{", `{"endpoint":"https://127.0.0.1/private"}`} {
		r := httptest.NewRequest(http.MethodPost, "https://ocman.test/", strings.NewReader(input))
		r.Header.Set("Origin", "https://ocman.test")
		w := httptest.NewRecorder()
		m.subscriptionStatus(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatal(w.Code)
		}
	}
	if err := m.store.db.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "https://ocman.test/", strings.NewReader(`{"endpoint":"https://fcm.googleapis.com/device"}`))
	r.Header.Set("Origin", "https://ocman.test")
	w := httptest.NewRecorder()
	m.subscriptionStatus(w, r)
	if w.Code != http.StatusInternalServerError {
		t.Fatal(w.Code)
	}
}

func TestExpiredEndpointSkipsRemainingMaterializedDeliveries(t *testing.T) {
	m := fixture(t)
	ctx := t.Context()
	sub := subscription(t)
	if err := m.store.save(ctx, sub); err != nil {
		t.Fatal(err)
	}
	candidates := []Candidate{{Key: "first"}, {Key: "second"}}
	m.d.Snapshot = func(context.Context) ([]Candidate, error) { return candidates, nil }
	for _, candidate := range candidates {
		if err := m.store.enqueue(ctx, candidate); err != nil {
			t.Fatal(err)
		}
	}
	calls := 0
	m.client.Transport = transport(func(*http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: http.StatusGone, Body: io.NopCloser(strings.NewReader(""))}, nil
	})
	if err := m.deliver(ctx); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("expired endpoint received %d requests", calls)
	}
}
