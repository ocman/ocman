package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/sessioncompaction"
	"github.com/ocman/ocman/internal/sessionplan"
)

func TestSnapshotBrowserCannotAdvanceHeadlessCursor(t *testing.T) {
	f := newFake(t, allCapabilities())
	f.hello.Capabilities.Replay = true
	f.reply("GET", "/sessions/s/snapshot", providerprotocol.Snapshot{Cursor: 100, Lease: "lease"})
	f.events = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "id: 101\ndata: {\"type\":\"message.part.delta\",\"properties\":{\"sessionID\":\"s\",\"delta\":\"new\"}}\n\n")
	}
	a := f.adapter(t)
	if err := a.ProxyEvents(t.Context(), "s", io.Discard, nil); err != nil {
		t.Fatal(err)
	}
	if a.seq != 0 {
		t.Fatal("browser skipped headless backlog", a.seq)
	}
	seen := 0
	a.SetEventHandler(func(providerprotocol.Event) { seen++ })
	if _, err := a.observe(1, providerprotocol.Event{Type: "permission.asked", Properties: json.RawMessage(`{"sessionID":"other","id":"p"}`)}); err != nil {
		t.Fatal(err)
	}
	if seen != 1 || len(a.permissions) != 1 {
		t.Fatal("headless event skipped", seen)
	}
}

func TestHeadlessReconnectRetainsLimitedState(t *testing.T) {
	f := newFake(t, allCapabilities())
	f.hello.Capabilities.Replay = true
	f.frames(`{"type":"session.idle","properties":{"sessionID":"s"}}`)
	a := f.adapter(t)
	a.live["s"] = platforms.LiveState{Status: string(db.StatusLimited)}
	if err := a.streamURL(t.Context(), "", 0, io.Discard, nil, "/events?consumer=headless&after=0", true); err != nil {
		t.Fatal(err)
	}
	for _, call := range f.calls {
		if strings.HasSuffix(call.path, "/ack") {
			t.Fatal("acknowledged unfinished limited turn")
		}
	}
}

func TestACPObservationReplayKeepsNoticesLiveAndRetriesFailedWrites(t *testing.T) {
	f := newFake(t, allCapabilities())
	f.hello.Capabilities.Replay = true
	f.reply("GET", "/sessions/s/snapshot", providerprotocol.Snapshot{Cursor: 1, Lease: "lease"})
	f.events = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		q := r.URL.Query()
		if q.Get("lease") == "lease" {
			if q.Get("notices") != "1" {
				t.Error("browser stream did not opt in to live notices")
			}
			_, _ = fmt.Fprint(w, "data: {\"type\":\"ocman.session.notice\",\"properties\":{\"sessionID\":\"other\",\"title\":\"not for us\"}}\n\n"+
				"data: {\"type\":\"ocman.session.notice\",\"properties\":{\"sessionID\":\"s\",\"title\":\"visible notice\"}}\n\n")
		}
		if q.Get("after") == "1" {
			_, _ = fmt.Fprint(w, "id: 2\ndata: {\"type\":\"ocman.session.plan\",\"properties\":{\"sessionID\":\"s\",\"plan\":{\"id\":\"p\"},\"observedAt\":1}}\n\n")
		}
		_, _ = fmt.Fprint(w, "id: 3\ndata: {\"type\":\"ocman.session.compaction\",\"properties\":{\"sessionID\":\"s\",\"id\":\"c\",\"status\":\"completed\",\"observedAt\":2}}\n\n"+
			"id: 4\ndata: {\"type\":\"session.status\",\"properties\":{\"sessionID\":\"s\",\"status\":{\"type\":\"busy\"}}}\n\n")
	}
	a := f.adapter(t)
	a.seq = 1
	writeErr := errors.New("observation storage unavailable")
	var plans, compactions int
	a.SetSessionEventSink(platforms.SessionEventSink{
		OnSessionPlan: func(_ context.Context, id string, change sessionplan.Change) error {
			plans++
			if id != "s" || change.Plan.ID != "p" {
				t.Fatalf("unexpected plan: %q %+v", id, change)
			}
			if plans == 1 {
				return writeErr
			}
			return nil
		},
		OnCompaction: func(_ context.Context, id string, patch sessioncompaction.Patch) error {
			compactions++
			if id != "s" || patch.ID != "c" || patch.Status != "completed" {
				t.Fatalf("unexpected compaction: %q %+v", id, patch)
			}
			if compactions == 1 {
				return writeErr
			}
			return nil
		},
	})
	var browser bytes.Buffer
	flushed := 0
	requireNoError(t, a.ProxyEvents(t.Context(), "s", &browser, func() { flushed++ }))
	if got := browser.String(); !strings.HasPrefix(got, `data: {"type":"ocman.session.notice"`) || !strings.Contains(got, "visible notice") ||
		!strings.Contains(got, "id: 4\n") || strings.Contains(got, "not for us") || strings.Contains(got, "id: 2\n") || strings.Contains(got, "id: 3\n") || flushed != 2 {
		t.Fatalf("unexpected browser stream (%d flushes): %s", flushed, got)
	}
	if a.seq != 1 || plans != 0 || compactions != 0 {
		t.Fatalf("browser advanced or persisted headless replay: cursor=%d plans=%d compactions=%d", a.seq, plans, compactions)
	}
	for _, want := range []uint64{1, 2, 4} {
		path := fmt.Sprintf("/events?consumer=headless&after=%d", a.seq)
		err := a.streamURL(t.Context(), "", a.seq, io.Discard, nil, path, true)
		if a.seq != want || (want < 4 && !errors.Is(err, writeErr)) || (want == 4 && err != nil) {
			t.Fatalf("after replay: cursor=%d, want %d; error=%v", a.seq, want, err)
		}
	}
	if plans != 2 || compactions != 2 {
		t.Fatalf("wanted one retry per failed observation: plans=%d compactions=%d", plans, compactions)
	}
}
