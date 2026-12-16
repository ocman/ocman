package owned

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/sessionfailure"
)

type gatedSource struct {
	sourceReader
	once             sync.Once
	entered, release chan struct{}
}

func (s *gatedSource) HistoryIdentity(ctx context.Context) (platforms.HistoryIdentity, error) {
	s.once.Do(func() { close(s.entered); <-s.release })
	return s.sourceReader.HistoryIdentity(ctx)
}

type eventPlatform struct {
	*nativePlatform
	sink platforms.SessionEventSink
}

func (p *eventPlatform) SetSessionEventSink(sink platforms.SessionEventSink) { p.sink = sink }

func TestTurnFailureCallbackPreservesCanonicalIdentityOnRetry(t *testing.T) {
	a, p, _ := fixture(t)
	native := &eventPlatform{nativePlatform: p}
	a.native = native
	var first string
	commitErr := context.DeadlineExceeded
	a.SetSessionEventSink(platforms.SessionEventSink{OnTurnFailure: func(_ context.Context, route string, f sessionfailure.Failure) error {
		if route != "test" || !sessioncatalog.IsID(f.SessionID) || f.EventID != "managed:stamped" || (first != "" && first != f.SessionID) {
			t.Fatalf("wrong failure identity on replay: %s %+v", route, f)
		}
		first = f.SessionID
		return commitErr
	}})
	f := sessionfailure.Failure{EventID: "managed:stamped", SessionID: "native", OccurredAt: 20, Message: "failed"}
	if got := native.sink.OnTurnFailure(t.Context(), "test", f); !errors.Is(got, commitErr) || first == "" {
		t.Fatalf("did not surface storage failure: %v", got)
	}
	commitErr = nil
	if err := native.sink.OnTurnFailure(t.Context(), "test", f); err != nil {
		t.Fatal(err)
	}
}

func TestLifecycleCallbacksUseCanonicalOwnerIdentityAndKeepQuotaMetadata(t *testing.T) {
	a, p, _ := fixture(t)
	native := &eventPlatform{nativePlatform: p}
	a.native = native
	var events []string
	a.SetSessionEventSink(platforms.SessionEventSink{
		OnSessionStatus: func(platform, id string, status db.SessionStatus, resetsAt int64) {
			if platform != "test" || !sessioncatalog.IsID(id) {
				t.Fatalf("native lifecycle metadata escaped: %s %s", platform, id)
			}
			if len(events) == 0 && (status != db.StatusLimited || resetsAt != 123) {
				t.Fatalf("quota lifecycle metadata changed: %s %d", status, resetsAt)
			}
			events = append(events, id)
		},
		OnSessionIdle: func(platform, id string) {
			if platform != "test" || len(events) != 2 || events[0] != id || events[1] != id {
				t.Fatalf("idle identity differs from status: %s %s %+v", platform, id, events)
			}
			events = append(events, id)
		},
	})
	native.sink.OnSessionStatus("test", "native", db.StatusLimited, 123)
	native.sink.OnSessionStatus("test", "native", db.StatusWaiting, 0)
	native.sink.OnSessionIdle("test", "native")
	if len(events) != 3 {
		t.Fatalf("lost lifecycle callbacks: %+v", events)
	}
	native.sink.OnSessionStatus("unrelated", "native", db.StatusBusy, 0)
	if len(events) != 3 {
		t.Fatal("unrelated source published lifecycle")
	}
}

func TestLifecycleCallbacksDrainNewEventsWithoutNativeContentReads(t *testing.T) {
	a, p, _ := fixture(t)
	native := &eventPlatform{nativePlatform: p}
	a.native = native
	count := 0
	a.SetSessionEventSink(platforms.SessionEventSink{OnSessionStatus: func(_ string, _ string, status db.SessionStatus, _ int64) {
		count++
		if status == db.StatusBusy {
			native.sink.OnSessionStatus("test", "native", db.StatusWaiting, 0)
		}
	}})
	native.sink.OnSessionStatus("test", "native", db.StatusBusy, 0)
	if count != 2 {
		t.Fatalf("event arriving during dispatch was left unflushed: %d", count)
	}
}

func TestDeferredIdleSurvivesConcurrentTerminalStatus(t *testing.T) {
	a, p, store := fixture(t)
	native := &eventPlatform{nativePlatform: p}
	a.native = native
	row, _, err := store.Reserve(t.Context(), sessioncatalog.Reservation{OwnerID: "owner", Platform: "test", Directory: "/repo", Origin: sessioncatalog.User, RequestKey: "pending", PayloadHash: strings.Repeat("a", 64)})
	if err != nil {
		t.Fatal(err)
	}
	idle := false
	a.SetSessionEventSink(platforms.SessionEventSink{OnSessionStatus: func(string, string, db.SessionStatus, int64) {}, OnSessionIdle: func(_ string, id string) { idle = id == row.ID }})
	gate := &gatedSource{sourceReader: a.reader, entered: make(chan struct{}), release: make(chan struct{})}
	a.reader = gate
	var release sync.Once
	t.Cleanup(func() { release.Do(func() { close(gate.release) }) })
	done := make(chan struct{})
	go func() { defer close(done); native.sink.OnSessionIdle("test", "native") }()
	select {
	case <-gate.entered:
	case <-time.After(time.Second):
		t.Fatal("lifecycle flush did not start")
	}
	native.sink.OnSessionStatus("test", "native", db.StatusWaiting, 0)
	release.Do(func() { close(gate.release) })
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("lifecycle flush did not complete")
	}
	if _, err := store.Attach(t.Context(), row.ID, a.binding("native")); err != nil {
		t.Fatal(err)
	}
	if err := a.CommitCreation(t.Context(), row.ID); err != nil {
		t.Fatal(err)
	}
	if !idle {
		t.Fatal("concurrent terminal status erased deferred idle edge")
	}
}
