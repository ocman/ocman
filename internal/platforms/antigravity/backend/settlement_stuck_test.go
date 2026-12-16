package backend

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/providersupervisor"
)

// When the spool refuses a settlement and its escalation alike, the turn
// stays owned: lifecycle and runtime inventory keep reporting busy so reload
// and detach stay fenced, sends get a retryable conflict carrying the reason,
// nothing claims idle, and the turn settles once the spool recovers. Fresh
// snapshots and inventory carry a nonterminal notice that needs no spool write.
func TestUnwritableSpoolReportsStuckSettlement(t *testing.T) {
	fastSettleRetry(t)
	b, _ := lagSession(t)
	s := b.get(fakeID)
	tr := beginTestTurn(t, b, s, "agy-live-stuck")
	viewer := httptest.NewServer(http.HandlerFunc(b.serveHTTP))
	defer viewer.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, viewer.URL+"/events?notices=1", nil)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := viewer.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Body.Close()
	reader := bufio.NewReader(stream.Body)
	var busy providerprotocol.Snapshot
	call(t, b, http.MethodGet, "/sessions/"+fakeID+"/snapshot", "", 200, &busy)
	if busy.Lease == "" || snapshotStatuses(t, b)[0].Type != "busy" {
		t.Fatal("expected a leased busy snapshot before escalation")
	}
	restore := breakSpool(t, b)
	done := runUnsent(b, s, tr)
	awaitStreamLine(t, reader, `"severity":"settlement-retry"`)
	lateReq, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/events?notices=1&after=%d&lease=%s", viewer.URL, busy.Cursor, busy.Lease), nil)
	if err != nil {
		t.Fatal(err)
	}
	late, err := viewer.Client().Do(lateReq)
	if err != nil {
		t.Fatal(err)
	}
	defer late.Body.Close()
	lateReader := bufio.NewReader(late.Body)
	awaitStreamLine(t, lateReader, `"severity":"settlement-retry"`)
	stuck := func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		return tr.stuck
	}
	deadline := time.Now().Add(5 * time.Second)
	for !stuck() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !stuck() {
		t.Fatal("settlement never escalated")
	}
	if got := b.lifecycle(s).Status; got != db.StatusBusy {
		t.Fatalf("lifecycle status %s while the turn is still owned, want busy", got)
	}
	for _, row := range b.inventory("") {
		if row.ID == fakeID && !platforms.ReloadSessionActive(row) {
			t.Fatalf("runtime inventory lets reload proceed while the turn is owned: %+v", row)
		}
		if row.ID == fakeID && (row.Notice == nil || row.Notice.Message == "") {
			t.Fatalf("runtime inventory hides the stuck settlement: %+v", row)
		}
	}
	if statuses := snapshotStatuses(t, b); len(statuses) != 1 || statuses[0].Type != "retry" || statuses[0].Message == "" {
		t.Fatalf("snapshot statuses %+v during stuck settlement, want one nonterminal retry notice", statuses)
	}
	b.mu.Lock()
	owned := s.turn == tr
	b.mu.Unlock()
	if !owned || !b.sup.Active(fakeID) {
		t.Fatal("an unpersisted settlement released the turn")
	}
	err = b.send(t.Context(), s, platforms.SendMessageRequest{Message: "again"})
	var status providersupervisor.StatusError
	if !errors.As(err, &status) || status.Status != http.StatusConflict || status.Err == nil ||
		status.Err.Error() == platforms.ErrBusy.Error() {
		t.Fatalf("send during stuck settlement = %v, want a 409 explaining the retry", err)
	}
	restore()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("settlement was not retried once the spool recovered")
	}
	awaitStreamLine(t, reader, `"type":"session.idle"`)
	awaitStreamLine(t, lateReader, `"type":"session.idle"`)
	for _, ev := range replay(t, b) {
		if ev.Type == "session.error" || ev.Type == "ocman.session.notice" {
			t.Fatalf("retry leaked into durable history: %+v", ev)
		}
	}
	if got := b.lifecycle(s).Status; got != db.StatusInterrupted || b.sup.Active(fakeID) {
		t.Fatalf("status %s, active %v after recovery", got, b.sup.Active(fakeID))
	}
	if statuses := snapshotStatuses(t, b); len(statuses) != 1 || statuses[0].Type != string(db.StatusInterrupted) {
		t.Fatalf("snapshot statuses %+v after recovery, want interrupted without a notice", statuses)
	}
	for _, row := range b.inventory("") {
		if row.ID == fakeID && row.Notice != nil {
			t.Fatalf("runtime inventory keeps a notice after settlement: %+v", row)
		}
	}
}

func awaitStreamLine(t *testing.T, r *bufio.Reader, want string) {
	t.Helper()
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatalf("missing live stream event %s: %v", want, err)
		}
		if strings.Contains(line, want) {
			return
		}
	}
}

type snapshotStatus struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

// snapshotStatuses returns the session.status payloads of a fresh snapshot,
// failing on any session.idle it carries.
func snapshotStatuses(t *testing.T, b *backend) []snapshotStatus {
	t.Helper()
	events, err := b.snapshot(t.Context(), fakeID)
	if err != nil {
		t.Fatal(err)
	}
	var statuses []snapshotStatus
	for _, e := range events {
		switch e.Type {
		case "session.idle":
			t.Fatalf("snapshot carries an idle edge: %s", e.Properties)
		case "session.status":
			var p struct {
				Status snapshotStatus `json:"status"`
			}
			if err := json.Unmarshal(e.Properties, &p); err != nil {
				t.Fatal(err)
			}
			statuses = append(statuses, p.Status)
		}
	}
	return statuses
}
