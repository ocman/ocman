package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessionfailure"
)

func watch(t *testing.T, a *Adapter) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); _ = a.WatchEvents(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
}

func waitUntil(t *testing.T, limit time.Duration, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(limit); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func streamLogs(hook *logtest.Hook) (lines []*log.Entry) {
	for _, e := range hook.AllEntries() {
		if strings.HasPrefix(e.Message, "headless event stream") {
			lines = append(lines, e)
		}
	}
	return lines
}

// A supervisor that dies mid-turn never sends the turn's end. Its last cached
// busy status must not outlive it, while the session stays available for a
// send, which relaunches the supervisor.
func TestBusyStatusEndsWithItsSupervisor(t *testing.T) {
	f := newFake(t, allCapabilities())
	died := make(chan struct{})
	var once sync.Once
	kill := func() { once.Do(func() { close(died) }) }
	t.Cleanup(kill)
	f.mu.Lock()
	f.events = func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-died:
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		default:
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if r.URL.Query().Get("after") == "0" {
			_, _ = fmt.Fprint(w, "id: 1\ndata: {\"type\":\"session.status\",\"properties\":{\"sessionID\":\"s\",\"status\":{\"type\":\"busy\"}}}\n\n")
			_, _ = fmt.Fprint(w, "id: 2\ndata: {\"type\":\"permission.asked\",\"properties\":{\"sessionID\":\"child\",\"id\":\"p\"}}\n\n")
		}
		w.(http.Flusher).Flush()
		select {
		case <-died:
		case <-r.Context().Done():
		}
	}
	f.mu.Unlock()
	a := f.adapter(t)
	watch(t, a)
	stored := func() db.Session {
		rows := []db.Session{{ID: "s", Status: db.StatusBusy}}
		if err := a.EnrichStoredSessions(t.Context(), rows, map[string]string{"child": "s"}); err != nil {
			t.Fatal(err)
		}
		return rows[0]
	}
	waitUntil(t, 5*time.Second, "live turn", func() bool { return stored().Status == db.StatusWaiting })
	kill()
	waitUntil(t, 10*time.Second, "stale status to clear", func() bool { return stored().Status == db.StatusInterrupted })
	if row := stored(); row.PendingPermission || !row.LiveConnection {
		t.Fatalf("after supervisor death = %+v", row)
	}
	if got := a.CachedSessionObservations(); len(got) != 0 {
		t.Fatalf("sidebar still shows %+v", got)
	}
}

// An event ocman rejects is fetched again on every reconnect. The log says so
// once, naming the stream, and says when it works again.
func TestRejectedEventIsLoggedOnceAndRecovers(t *testing.T) {
	hook := logtest.NewGlobal()
	defer hook.Reset()
	f := newFake(t, allCapabilities())
	var attempts atomic.Int32
	var fixed atomic.Bool
	f.mu.Lock()
	f.events = func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		if !fixed.Load() {
			_, _ = fmt.Fprint(w, "id: 1\ndata: {\"type\":\"session.status\",\"properties\":{\"sessionID\":\"s\",\"status\":{\"type\":\"levitating\"}}}\n\n")
			return
		}
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}
	f.mu.Unlock()
	watch(t, f.adapter(t))
	waitUntil(t, 10*time.Second, "retries", func() bool { return attempts.Load() >= 4 })
	lines := streamLogs(hook)
	if len(lines) != 1 {
		t.Fatalf("%d log lines after %d attempts, want 1", len(lines), attempts.Load())
	}
	line := lines[0]
	if err, _ := line.Data[log.ErrorKey].(error); line.Level != log.WarnLevel || err == nil || !strings.Contains(err.Error(), "levitating") ||
		line.Data["platform"] != "fake" || line.Data["endpoint"] != f.socket || line.Data["cursor"] != uint64(0) {
		t.Fatalf("log line = %v %v", line.Level, line.Data)
	}
	fixed.Store(true)
	waitUntil(t, 15*time.Second, "recovery", func() bool { return len(streamLogs(hook)) == 2 })
	if got := streamLogs(hook)[1]; got.Level != log.InfoLevel || !strings.Contains(got.Message, "recovered") {
		t.Fatalf("recovery line = %q", got.Message)
	}
}

func TestStreamHealthBackoffAndLogLimit(t *testing.T) {
	hook := logtest.NewGlobal()
	defer hook.Reset()
	now := time.Unix(0, 0)
	h := &streamHealth{now: func() time.Time { return now }}
	refused := errors.New("refused")
	var delays []time.Duration
	for range 6 {
		delays = append(delays, h.ended(refused, 7, false))
	}
	want := []time.Duration{250 * time.Millisecond, 500 * time.Millisecond, time.Second, 2 * time.Second, 4 * time.Second, 4 * time.Second}
	if !slices.Equal(delays, want) {
		t.Fatalf("delays = %v, want %v", delays, want)
	}
	logged := func() int { return len(streamLogs(hook)) }
	if logged() != 1 {
		t.Fatalf("%d lines for an unchanged failure", logged())
	}
	h.ended(errors.New("rejected"), 7, false)
	if logged() != 2 {
		t.Fatal("a changed failure was not logged")
	}
	now = now.Add(streamLogEvery)
	h.ended(errors.New("rejected"), 7, false)
	if logged() != 3 {
		t.Fatal("a lasting failure was not logged again")
	}
	h.working()
	h.working()
	if logged() != 4 {
		t.Fatal("recovery was not logged exactly once")
	}
	// A working stream that ends, such as a supervisor stopping, is no failure.
	if delay := h.ended(nil, 7, true); delay != streamRetryMin || logged() != 4 {
		t.Fatalf("clean end: delay %s, %d lines", delay, logged())
	}
	if h.ended(nil, 7, false); logged() != 5 || !errors.Is(streamLogs(hook)[4].Data[log.ErrorKey].(error), errStreamClosed) {
		t.Fatal("a stream that closes at once was not logged")
	}
}

// A stream can reconnect and still fail to deliver: here recording a failed
// turn keeps failing, so the cursor never moves. Reopening it must not renew the
// grace that keeps the last cached status on screen, however long each attempt
// spends on the event before it fails. Applying the event ends the outage.
func TestBusyStatusEndsWhileReplayKeepsFailing(t *testing.T) {
	hook := logtest.NewGlobal()
	t.Cleanup(hook.Reset)
	for name, delay := range map[string]time.Duration{"at once": 0, "slower than the uptime check": streamStable + 500*time.Millisecond} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFake(t, allCapabilities())
			f.frames(
				`{"type":"session.status","properties":{"sessionID":"s","status":{"type":"busy"}}}`,
				`{"type":"session.error","properties":{"sessionID":"s","error":{"name":"APIError"}}}`,
			)
			a := f.adapter(t)
			var attempts atomic.Int32
			var fixed atomic.Bool
			a.SetSessionEventSink(platforms.SessionEventSink{OnTurnFailure: func(context.Context, string, sessionfailure.Failure) error {
				if fixed.Load() {
					return nil
				}
				time.Sleep(delay)
				attempts.Add(1)
				return errors.New("disk full")
			}})
			watch(t, a)
			shown := func() (stored, sidebar bool) {
				rows := []db.Session{{ID: "s", Status: db.StatusBusy}}
				if err := a.EnrichStoredSessions(t.Context(), rows, nil); err != nil {
					t.Fatal(err)
				}
				return rows[0].Status == db.StatusBusy, len(a.CachedSessionObservations()) != 0
			}
			waitUntil(t, 5*time.Second, "live turn", func() bool { stored, sidebar := shown(); return stored && sidebar })
			waitUntil(t, 15*time.Second, "stale status to clear", func() bool { stored, sidebar := shown(); return !stored && !sidebar })
			before := attempts.Load()
			waitUntil(t, 20*time.Second, "two more retries", func() bool {
				if stored, sidebar := shown(); stored || sidebar {
					t.Fatalf("a retry revived stale status: stored=%v sidebar=%v", stored, sidebar)
				}
				return attempts.Load() >= before+2
			})
			if live := a.LiveStatus("s"); live == nil || live.Status != "busy" {
				t.Fatalf("cleanup and ownership checks lost the turn: %+v", live)
			}
			lines := slices.DeleteFunc(streamLogs(hook), func(e *log.Entry) bool { return e.Data["endpoint"] != f.socket })
			if len(lines) != 1 {
				t.Fatalf("%d log lines for one lasting failure", len(lines))
			}
			fixed.Store(true)
			waitUntil(t, 15*time.Second, "status after recovery", func() bool { stored, sidebar := shown(); return stored && sidebar })
		})
	}
}

// Request URLs carry query strings, which logs must not.
func TestStreamFailureLogOmitsTheRequestURL(t *testing.T) {
	hook := logtest.NewGlobal()
	defer hook.Reset()
	f := newFake(t, allCapabilities())
	a := f.adapter(t)
	if err := os.Remove(f.socket); err != nil {
		t.Fatal(err)
	}
	a.client.CloseIdleConnections()
	watch(t, a)
	waitUntil(t, 5*time.Second, "failure log", func() bool { return len(streamLogs(hook)) > 0 })
	err, _ := streamLogs(hook)[0].Data[log.ErrorKey].(error)
	if err == nil || strings.Contains(err.Error(), "consumer=") || !strings.Contains(err.Error(), "dial unix") {
		t.Fatalf("logged error = %v", err)
	}
}

// A stream that stays open ends the outage, so its state is shown again.
func TestLiveStateReturnsWithAWorkingStream(t *testing.T) {
	f := newFake(t, allCapabilities())
	a := f.adapter(t)
	a.live["s"] = platforms.LiveState{Status: "busy"}
	a.headlessConnected, a.headlessLost = true, time.Now().Add(-time.Minute)
	if len(a.CachedSessionObservations()) != 0 {
		t.Fatal("a stream that has not proved itself revived stale state")
	}
	a.headlessWorking()
	if a.CachedSessionObservations()["s"].Status != "busy" {
		t.Fatal("a working stream still hides live state")
	}
	a.headlessConnected, a.headlessLost = false, time.Now().Add(-time.Minute)
	a.headlessWorking()
	if a.headlessLost.IsZero() {
		t.Fatal("a stream that already dropped ended the outage")
	}
}
