package notifications

import (
	"context"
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
