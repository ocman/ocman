package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/queuesvc"
	"github.com/ocman/ocman/internal/state"
)

func TestSwitchCancelledPreparation(t *testing.T) {
	f := newSwitchSendFixture(t)
	if w := f.post(`{"message":"later","switchTo":"test","queue":true}`); w.Code != 202 {
		t.Fatal(w.Code)
	}
	row, err := f.s.stateDB.HeadQueuedMessage(t.Context(), "old", sendSwitchRoot)
	if err != nil || row == nil {
		t.Fatal(err)
	}
	plan, err := f.s.sendQueuedSwitch(t.Context(), *row, platforms.SendMessageRequest{SessionID: sendSwitchRoot, Message: row.Text}, func(string, string) error { return context.DeadlineExceeded })
	if plan.Release != nil {
		defer plan.Release()
	}
	if !errors.Is(err, queuesvc.ErrDeferred) || f.queued(t, "old", sendSwitchRoot) != 1 {
		t.Fatal(err)
	}
}

func TestSwitchRejectsUnprivilegedPeer(t *testing.T) {
	for _, queue := range []string{"false", "true"} {
		f := newSwitchSendFixture(t)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/session/"+sendSwitchRoot+"/message?platform=old", strings.NewReader(`{"message":"run","switchTo":"test","queue":`+queue+`}`))
		r.RemoteAddr = "203.0.113.1:9999"
		serveSessionRoute(f.s.handleSessionMessage, w, r)
		if w.Code != http.StatusForbidden || len(f.sent) > 0 || f.queued(t, "old", sendSwitchRoot) > 0 {
			t.Errorf("queue=%s: %d", queue, w.Code)
		}
	}
}

func TestSwitchEmptyHistoryDeliveryGate(t *testing.T) {
	f := newSwitchSendFixture(t)
	old, _ := f.s.registry.Get("old")
	p := old.(*fakePlatform)
	read := p.SessionFn
	p.SessionFn = func(id string) (*platforms.SessionDetail, error) { d, err := read(id); d.Parts = nil; return d, err }
	if err := f.s.queueSvc().Enqueue(t.Context(), "old", true, platforms.SendMessageRequest{SessionID: sendSwitchRoot, Message: "held"}); err != nil {
		t.Fatal(err)
	}
	token := confirmToken(t, f.post(`{"message":"first","switchTo":"test"}`))
	f.fail = errDestinationRejected
	f.post(`{"message":"first","switchTo":"test","confirm":"` + token + `"}`)
	f.fail = nil
	f.s.queueSvc().Flush(t.Context(), "test", sendSwitchDest)
	if len(f.sent) != 1 || f.queued(t, "test", sendSwitchDest) != 1 {
		t.Fatalf("follow-up overtook first send: %+v", f.sent)
	}
}

func TestSwitchSameTargetDeleted(t *testing.T) {
	f := newSwitchSendFixture(t)
	row := state.QueuedMessage{ID: "removed", Platform: "test", SwitchTo: "test", SessionID: sendSwitchDest}
	plan, err := f.s.sendQueuedSwitch(t.Context(), row, platforms.SendMessageRequest{SessionID: sendSwitchDest, Message: "removed"}, nil)
	if plan.Release != nil {
		defer plan.Release()
	}
	if !errors.Is(err, queuesvc.ErrDeferred) || len(f.sent) != 0 {
		t.Fatalf("deleted row delivered: %v %+v", err, f.sent)
	}
}
