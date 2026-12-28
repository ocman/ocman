package claudeprovider

import (
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/platforms/claude/provider/claudetest"
)

// Schedules live in the child: stopping it when idle would silently end them.
func TestIdleChildWithSchedulesKeepsRunning(t *testing.T) {
	h := startLive(t, writeFixture(t, `{"direction":"stdin","message":{"type":"user"}}
`+stopHookRow("stop-1", `[{"id":"c1","schedule":"0 * * * *","recurring":true,"prompt":"tick"}]`)+`
{"direction":"stdout","message":{"type":"result","subtype":"success"}}
{"direction":"stdin","message":{"type":"user"}}
`+stopHookRow("stop-2", "[]")+`
{"direction":"stdout","message":{"type":"result","subtype":"success"}}
{"direction":"stdin","message":{"type":"user"}}
`), func(o *Options) { o.IdleTimeout = 50 * time.Millisecond })
	id := h.create(t)
	h.send(t, id, "every hour, tick")
	waitFor(t, "first turn", func() bool { _, _, n := h.events.get(id); return n == 1 })
	time.Sleep(300 * time.Millisecond)
	if h.procs() != 1 {
		t.Fatal("the idle stop ended a live schedule")
	}
	h.send(t, id, "cancel it")
	waitFor(t, "idle stop once no schedule is left", func() bool { return h.procs() == 0 })
}

func TestEvictionPrefersAChildWithoutSchedules(t *testing.T) {
	for range 20 { // map order is random
		child := func(id string, crons ...sessionCron) *proc {
			done := make(chan struct{})
			close(done)
			return &proc{id: id, done: done, stdin: nopStdin{}, schedulesKnown: true, schedules: crons}
		}
		l := newLive(nil, Options{IdleTimeout: time.Hour}, "2.1.289")
		l.procs["scheduled"], l.procs["plain"] = child("scheduled", sessionCron{ID: "c1"}), child("plain")
		if !l.evictLocked(true) || l.procs["scheduled"] == nil || l.procs["plain"] != nil {
			t.Fatalf("evicted the scheduled child: %v", l.procs)
		}
		// Alone it still gives way, or other sessions could never start.
		if l.evictLocked(false) || !l.evictLocked(true) || len(l.procs) != 0 {
			t.Fatal("a scheduled child blocks the pool")
		}
	}
}

type nopStdin struct{}

func (nopStdin) Write(b []byte) (int, error) { return len(b), nil }
func (nopStdin) Close() error                { return nil }

const scheduledFixtureCrons = `[{"id":"c1","schedule":"0 * * * *","recurring":true,"prompt":"tick"}]`

func startScheduled(t *testing.T, tweak func(*Options)) *liveHarness {
	t.Helper()
	h := startLive(t, writeFixture(t, `{"direction":"stdin","message":{"type":"user"}}
`+stopHookRow("stop-1", scheduledFixtureCrons)+`
{"direction":"stdout","message":{"type":"result","subtype":"success"}}
{"direction":"stdin","message":{"type":"user"}}
`), tweak)
	h.turn(t, h.create(t), 1)
	return h
}

// Slots are shared by every project's supervisor, so one project's schedules
// must outlive another project's plain idle child.
func TestSlotWaiterTakesAnotherProjectsPlainChildFirst(t *testing.T) {
	slots := t.TempDir()
	shared := func(o *Options) { o.SlotDir, o.MaxProcs, o.IdleTimeout = slots, 2, time.Hour }
	scheduled := startScheduled(t, shared)
	plain := startLive(t, claudetest.Fixture("plain.jsonl"), shared)
	plain.turn(t, plain.create(t), 1)
	waiting := startLive(t, claudetest.Fixture("plain.jsonl"), shared)
	waiting.turn(t, waiting.create(t), 1)
	time.Sleep(3 * slotPoll)
	if scheduled.procs() != 1 || plain.procs() != 0 {
		t.Fatalf("scheduled = %d, plain = %d; want only the plain child stopped", scheduled.procs(), plain.procs())
	}
}

// Without a plain idle child anywhere, a waiter still gets its turn.
func TestSlotWaiterTakesAScheduledChildAfterTheGrace(t *testing.T) {
	slots := t.TempDir()
	shared := func(o *Options) {
		o.SlotDir, o.MaxProcs, o.IdleTimeout, o.scheduleGrace = slots, 1, time.Hour, 2*slotPoll
	}
	scheduled := startScheduled(t, shared)
	waiting := startLive(t, claudetest.Fixture("plain.jsonl"), shared)
	waiting.turn(t, waiting.create(t), 1)
	if scheduled.procs() != 0 {
		t.Fatal("two children ran in one slot")
	}
}

// Every project sees the same waiter, but one freed slot is enough for it.
func TestSlotWaiterEndsOneProjectsSchedulesOnly(t *testing.T) {
	slots := t.TempDir()
	shared := func(o *Options) {
		o.SlotDir, o.MaxProcs, o.IdleTimeout, o.scheduleGrace = slots, 3, time.Hour, 2*slotPoll
	}
	projects := []*liveHarness{startScheduled(t, shared), startScheduled(t, shared), startScheduled(t, shared)}
	waiting := startLive(t, claudetest.Fixture("plain.jsonl"), shared)
	waiting.turn(t, waiting.create(t), 1)
	time.Sleep(3 * slotPoll)
	left := 0
	for _, project := range projects {
		left += project.procs()
	}
	if left != 2 {
		t.Fatalf("%d of 3 scheduled children left, want 2", left)
	}
}

// However late another project's plain child turns idle, it gives way first,
// also while it is still exiting.
func TestScheduledChildOutlivesAnExitingPlainChild(t *testing.T) {
	slots := t.TempDir()
	shared := func(o *Options) {
		o.SlotDir, o.MaxProcs, o.IdleTimeout, o.scheduleGrace = slots, 1, time.Hour, time.Nanosecond
	}
	scheduled := startScheduled(t, shared)
	opts := Options{}
	shared(&opts)
	other := newLive(nil, opts, "2.1.289")
	plain := &proc{id: "plain", done: make(chan struct{}), stdin: nopStdin{}}
	other.mu.Lock()
	other.procs["plain"] = plain
	other.armProcessIdleLocked(plain)
	delete(other.procs, "plain")
	other.retiring = map[*proc]bool{plain: true}
	other.claimYieldLocked()
	other.mu.Unlock()
	waiter, err := prepareSlotWaiter(slots)
	if err != nil {
		t.Fatal(err)
	}
	defer dropWaiter(waiter)
	if err := waiter.publish(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(4 * slotPoll)
	if scheduled.procs() != 1 {
		t.Fatal("schedules ended while a plain child was giving way")
	}
	other.mu.Lock()
	plain.idle.Stop()
	delete(other.retiring, plain)
	other.claimYieldLocked()
	other.mu.Unlock()
	waitFor(t, "schedules give way once nothing else can", func() bool { return scheduled.procs() == 0 })
}

func yieldFixture(t *testing.T) (l *live, waiter *slotWaiter) {
	t.Helper()
	slots := t.TempDir()
	l = newLive(nil, Options{SlotDir: slots, MaxProcs: 1, IdleTimeout: time.Hour}, "2.1.289")
	done := make(chan struct{})
	close(done)
	release, ok, err := trySlot(slots, "slot", 1)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	l.procs["scheduled"] = &proc{id: "scheduled", done: done, stdin: nopStdin{}, schedules: []sessionCron{{ID: "c1"}}, release: release}
	waiter, err = prepareSlotWaiter(slots)
	if err != nil {
		t.Fatal(err)
	}
	if err := waiter.publish(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { dropWaiter(waiter); l.stopAll() })
	return l, waiter
}

func (w *slotWaiter) age(t *testing.T, d time.Duration) {
	t.Helper()
	if err := os.Chtimes(w.path, time.Time{}, time.Now().Add(-d)); err != nil {
		t.Fatal(err)
	}
}

// The waiter that ran out of patience can be gone when its turn comes; the
// grace of the one that replaced it has only begun.
func TestFreshWaiterDoesNotInheritAnExpiredGrace(t *testing.T) {
	l, waiter := yieldFixture(t)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.evictLocked(true) {
		t.Fatal("schedules ended for a waiter within its grace")
	}
	waiter.age(t, time.Minute)
	if !l.evictLocked(true) {
		t.Fatal("schedules never give way")
	}
}

// A waiter that is just taking a slot still has its wait file.
func TestScheduledChildOutlivesAWaiterBeingAdmitted(t *testing.T) {
	l, waiter := yieldFixture(t)
	waiter.age(t, time.Minute)
	admit, err := l.lockSlots("admit", syscall.LOCK_SH)
	if err != nil || admit == nil {
		t.Fatal(admit, err)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.evictLocked(true) {
		t.Fatal("schedules ended for a waiter that already has a slot")
	}
	_ = admit.Close()
	if !l.evictLocked(true) {
		t.Fatal("schedules never give way")
	}
}
