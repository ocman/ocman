package claudeprovider

import (
	"testing"
	"time"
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
		if !l.evictLocked() || l.procs["scheduled"] == nil || l.procs["plain"] != nil {
			t.Fatalf("evicted the scheduled child: %v", l.procs)
		}
		// Alone it still gives way, or other sessions could never start.
		if !l.evictLocked() || len(l.procs) != 0 {
			t.Fatal("a scheduled child blocks the pool")
		}
	}
}

type nopStdin struct{}

func (nopStdin) Write(b []byte) (int, error) { return len(b), nil }
func (nopStdin) Close() error                { return nil }
