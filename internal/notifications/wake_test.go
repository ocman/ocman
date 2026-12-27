package notifications

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// wakeFixture runs the module with a backstop far beyond the test, so every
// snapshot after the first comes from Wake.
func wakeFixture(t *testing.T, wakeDelay, minGap time.Duration) (*Module, *atomic.Int32) {
	t.Helper()
	m := fixture(t)
	if err := m.store.save(t.Context(), subscription(t)); err != nil {
		t.Fatal(err)
	}
	m.wakeDelay, m.minSnapshotGap = wakeDelay, minGap
	var snapshots atomic.Int32
	m.d.Snapshot = func(context.Context) ([]Candidate, error) {
		snapshots.Add(1)
		return nil, nil
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); m.run(ctx, time.Hour, time.Hour) }()
	t.Cleanup(func() { cancel(); <-done })
	awaitSnapshots(t, &snapshots, 1)
	return m, &snapshots
}

func awaitSnapshots(t *testing.T, snapshots *atomic.Int32, want int32) {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Second); snapshots.Load() < want; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("snapshots = %d, want %d", snapshots.Load(), want)
		}
	}
}

func TestWakeRunsSnapshotBeforeBackstop(t *testing.T) {
	m, snapshots := wakeFixture(t, time.Millisecond, 0)
	m.Wake()
	awaitSnapshots(t, snapshots, 2)
}

func TestWakeBurstCoalescesIntoOneSnapshot(t *testing.T) {
	m, snapshots := wakeFixture(t, 50*time.Millisecond, 0)
	for range 10 {
		m.Wake()
	}
	awaitSnapshots(t, snapshots, 2)
	time.Sleep(150 * time.Millisecond)
	if got := snapshots.Load(); got != 2 {
		t.Fatalf("a burst of wakes ran %d snapshots after the first, want 1", got-1)
	}
}

func TestWakePendingReportsQueuedWake(t *testing.T) {
	m := New(Deps{})
	if m.WakePending() {
		t.Fatal("new module reports a pending wake")
	}
	m.Wake()
	m.Wake()
	if !m.WakePending() {
		t.Fatal("wake was not queued")
	}
}

func TestSettleDelay(t *testing.T) {
	for _, tc := range []struct {
		name      string
		sinceLast time.Duration
		want      time.Duration
	}{
		{name: "long idle waits only the settle delay", sinceLast: time.Minute, want: 750 * time.Millisecond},
		{name: "recent run waits out the minimum gap", sinceLast: 100 * time.Millisecond, want: 900 * time.Millisecond},
		{name: "run exactly at the gap waits the settle delay", sinceLast: 250 * time.Millisecond, want: 750 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := settleDelay(tc.sinceLast, 750*time.Millisecond, time.Second); got != tc.want {
				t.Fatalf("settleDelay(%s) = %s, want %s", tc.sinceLast, got, tc.want)
			}
		})
	}
}

// Wakes only cover reported changes, so they must not postpone the check that
// reads everything again.
func TestBackstopRunsWhileWakesKeepComing(t *testing.T) {
	m := fixture(t)
	if err := m.store.save(t.Context(), subscription(t)); err != nil {
		t.Fatal(err)
	}
	m.wakeDelay, m.minSnapshotGap = time.Millisecond, 0
	m.d.Snapshot = func(context.Context) ([]Candidate, error) {
		m.Wake()
		return nil, nil
	}
	var forgets atomic.Int32
	m.d.Forget = func() { forgets.Add(1) }
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); m.run(ctx, 200*time.Millisecond, time.Hour) }()
	t.Cleanup(func() { cancel(); <-done })
	awaitSnapshots(t, &forgets, 3) // The baseline, then two backstops.
}

func TestCancelDuringWakeSettleStopsRun(t *testing.T) {
	m := fixture(t)
	if err := m.store.save(t.Context(), subscription(t)); err != nil {
		t.Fatal(err)
	}
	m.wakeDelay = time.Hour
	var snapshots atomic.Int32
	m.d.Snapshot = func(context.Context) ([]Candidate, error) {
		snapshots.Add(1)
		return nil, nil
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); m.run(ctx, time.Hour, time.Hour) }()
	awaitSnapshots(t, &snapshots, 1)
	m.Wake()
	for deadline := time.Now().Add(2 * time.Second); m.WakePending(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("snapshot loop did not take the wake")
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("run kept waiting out the wake delay after cancellation")
	}
	if got := snapshots.Load(); got != 1 {
		t.Fatalf("cancelled wake ran %d extra snapshots", got-1)
	}
}

// TestFirstSubscriptionEstablishesBaseline guards the alert raised between the
// first device subscribing and the next check: without a baseline taken at
// subscription, that check would absorb it as history and never send it.
func TestFirstSubscriptionEstablishesBaseline(t *testing.T) {
	m := fixture(t)
	candidates := []Candidate{{Key: "historical"}}
	m.d.Snapshot = func(context.Context) ([]Candidate, error) { return candidates, nil }
	if err := m.tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(subscription(t))
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "https://ocman.test/api/notifications/subscribe", strings.NewReader(string(data)))
	r.Header.Set("Origin", "https://ocman.test")
	w := httptest.NewRecorder()
	m.subscribe(w, r)
	if w.Code != http.StatusNoContent {
		t.Fatalf("subscribe status = %d: %s", w.Code, w.Body.String())
	}
	candidates = append(candidates, Candidate{Key: "fresh"})
	if err := m.tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	rows, err := m.store.db.QueryContext(t.Context(), `SELECT event FROM push_delivery`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var events []string
	for rows.Next() {
		var event string
		if err := rows.Scan(&event); err != nil {
			t.Fatal(err)
		}
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0] != "fresh" {
		t.Fatalf("queued %v, want only the alert raised after subscribing", events)
	}
}

func subscribeRequest(t *testing.T, m *Module, endpoint string) *httptest.ResponseRecorder {
	t.Helper()
	sub := subscription(t)
	sub.Endpoint = endpoint
	data, err := json.Marshal(sub)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "https://ocman.test/api/notifications/subscribe", strings.NewReader(string(data)))
	r.Header.Set("Origin", "https://ocman.test")
	w := httptest.NewRecorder()
	m.subscribe(w, r)
	return w
}

// TestFirstSubscriptionWithoutBaselineIsRetryable covers a first device whose
// baseline read fails: activating it anyway would let the next successful
// check absorb a new alert as history, so it is refused and retried.
func TestFirstSubscriptionWithoutBaselineIsRetryable(t *testing.T) {
	const firstDevice = "https://fcm.googleapis.com/fcm/send/first-device"
	m := fixture(t)
	reads := 0
	readErr := errors.New("owner read timed out")
	candidates := []Candidate{{Key: "historical"}}
	m.d.Snapshot = func(context.Context) ([]Candidate, error) {
		reads++
		return candidates, readErr
	}
	if w := subscribeRequest(t, m, firstDevice); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("subscribe without a baseline = %d, want 503", w.Code)
	}
	if n, err := m.store.count(t.Context()); err != nil || n != 0 {
		t.Fatalf("refused subscription was saved: %d %v", n, err)
	}
	readErr = nil
	if w := subscribeRequest(t, m, firstDevice); w.Code != http.StatusNoContent {
		t.Fatalf("retried subscribe = %d: %s", w.Code, w.Body.String())
	}
	candidates = append(candidates, Candidate{Key: "fresh"})
	if err := m.tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := queuedEvents(t, m); len(got) != 1 || got[0] != "fresh" {
		t.Fatalf("queued %v, want only the alert raised after subscribing", got)
	}
	before := reads
	if w := subscribeRequest(t, m, "https://fcm.googleapis.com/fcm/send/second-device"); w.Code != http.StatusNoContent {
		t.Fatalf("second device subscribe = %d", w.Code)
	}
	if reads != before {
		t.Fatal("a device subscribing with a baseline in place re-read it")
	}
	if n, err := m.store.count(t.Context()); err != nil || n != 2 {
		t.Fatalf("subscriptions = %d %v, want both devices", n, err)
	}
}

func queuedEvents(t *testing.T, m *Module) []string {
	t.Helper()
	rows, err := m.store.db.QueryContext(t.Context(), `SELECT event FROM push_delivery ORDER BY event`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var events []string
	for rows.Next() {
		var event string
		if err := rows.Scan(&event); err != nil {
			t.Fatal(err)
		}
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return events
}
