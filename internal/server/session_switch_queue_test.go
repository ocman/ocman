package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessionhandoff"
)

// switchRaceWindow is how long a race test lets a switch run on its own
// before releasing the paused queue operation it races.
const switchRaceWindow = 300 * time.Millisecond

func (f *switchSendFixture) postAsync(body string) <-chan *httptest.ResponseRecorder {
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- f.post(body) }()
	return done
}

// waitOrWindow returns the switch response if it finished within the race
// window, or nil while it is still waiting.
func waitOrWindow(done <-chan *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	select {
	case w := <-done:
		return w
	case <-time.After(switchRaceWindow):
		return nil
	}
}

func (f *switchSendFixture) queued(t *testing.T, platform, id string) int {
	t.Helper()
	n, err := f.s.stateDB.CountQueuedMessages(t.Context(), platform, id)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func confirmToken(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var confirm platforms.SwitchConfirmation
	if err := json.Unmarshal(w.Body.Bytes(), &confirm); w.Code != http.StatusConflict || err != nil || confirm.Token == "" {
		t.Fatalf("expected a confirmation: %d %s", w.Code, w.Body.String())
	}
	return confirm.Token
}

// Regression: a forced enqueue that resolved the conversation before its
// first switch must not write its row on the old key after the switch moved
// the queue, where the retired-send guard makes it undeliverable.
func TestFirstSwitchRacingForcedEnqueueKeepsTheRow(t *testing.T) {
	f := newSwitchSendFixture(t)
	resolved, proceed := make(chan struct{}), make(chan struct{})
	var once sync.Once
	afterEnqueueResolved = func() { once.Do(func() { close(resolved); <-proceed }) }
	t.Cleanup(func() { afterEnqueueResolved = func() {} })
	enqueued := make(chan error, 1)
	go func() {
		enqueued <- f.s.enqueueConversation(t.Context(), "old", true, platforms.SendMessageRequest{SessionID: sendSwitchRoot, Message: "PR update"})
	}()
	<-resolved
	switched := f.postAsync(`{"message":"continue here","switchTo":"test"}`)
	w := waitOrWindow(switched)
	close(proceed)
	if err := <-enqueued; err != nil {
		t.Fatal(err)
	}
	if w == nil {
		w = <-switched
	}
	if w.Code == http.StatusConflict {
		// The switch waited for the admitted row, so the user confirms moving it.
		w = f.post(`{"message":"continue here","switchTo":"test","confirm":"` + confirmToken(t, w) + `"}`)
	}
	if w.Code != http.StatusNoContent {
		t.Fatalf("switch: %d %s", w.Code, w.Body.String())
	}
	if old, moved := f.queued(t, "old", sendSwitchRoot), f.queued(t, "test", sendSwitchDest); old != 0 || moved != 1 {
		t.Fatalf("queued old=%d destination=%d", old, moved)
	}
}

// Regression: when the initiating send fails, a follow-up moved by the switch
// must not drain to the destination before the pending brief is delivered.
// It waits without spending its failure budget, then drains after the retry.
func TestMovedFollowUpWaitsForTheTransferBrief(t *testing.T) {
	f := newSwitchSendFixture(t)
	if err := f.s.queueSvc().Enqueue(t.Context(), "old", true, platforms.SendMessageRequest{SessionID: sendSwitchRoot, Message: "held follow-up"}); err != nil {
		t.Fatal(err)
	}
	token := confirmToken(t, f.post(`{"message":"continue here","switchTo":"test"}`))
	f.fail = errDestinationRejected
	if w := f.post(`{"message":"continue here","switchTo":"test","confirm":"` + token + `"}`); w.Header().Get(SwitchedHeader) != "test" {
		t.Fatalf("switch: %d %s", w.Code, w.Body.String())
	}
	f.fail, f.sent = nil, nil
	f.s.queueSvc().Flush(t.Context(), "test", sendSwitchDest)
	held, err := f.s.stateDB.ListQueuedMessages(t.Context(), "test", sendSwitchDest)
	if err != nil || len(f.sent) != 0 || len(held) != 1 || held[0].Attempts != 0 {
		t.Fatalf("drained before the brief: sent %+v held %+v %v", f.sent, held, err)
	}
	a, err := f.s.handoffModule().Active(t.Context(), sendSwitchRoot)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.sendNow(sessionhandoff.WithSegment(t.Context(), a), "test", platforms.SendMessageRequest{SessionID: sendSwitchDest, Message: "continue here"}); err != nil {
		t.Fatal(err)
	}
	f.s.queueSvc().Flush(t.Context(), "test", sendSwitchDest)
	if len(f.sent) != 2 || !strings.HasPrefix(f.sent[0].Message, "Ocman conversation history") || f.sent[1].Message != "held follow-up" {
		t.Fatalf("sent %+v", f.sent)
	}
}

// Regression: a drain that passed preparation and paused must not deliver to
// the execution a switch retired, or dequeue the row the switch moved.
func TestDrainPausedAfterPreparationFencesTheSwitch(t *testing.T) {
	f := newSwitchSendFixture(t)
	old, _ := f.s.registry.Get("old")
	inSend, proceed := make(chan struct{}), make(chan struct{})
	var retired bool
	old.(*fakePlatform).SendMessageFn = func(req platforms.SendMessageRequest) error {
		close(inSend)
		<-proceed
		a, err := f.s.handoffModule().Active(t.Context(), sendSwitchRoot)
		retired = err != nil || a.Root != ""
		return nil
	}
	if err := f.s.queueSvc().Enqueue(t.Context(), "old", true, platforms.SendMessageRequest{SessionID: sendSwitchRoot, Message: "held follow-up"}); err != nil {
		t.Fatal(err)
	}
	token := confirmToken(t, f.post(`{"message":"continue here","switchTo":"test"}`))
	drained := make(chan struct{})
	go func() {
		f.s.queueSvc().Flush(t.Context(), "old", sendSwitchRoot)
		close(drained)
	}()
	<-inSend
	switched := f.postAsync(`{"message":"continue here","switchTo":"test","confirm":"` + token + `"}`)
	w := waitOrWindow(switched)
	close(proceed)
	<-drained
	if w == nil {
		w = <-switched
	}
	if retired {
		t.Fatal("drain delivered to the retired execution")
	}
	if w.Code != http.StatusNoContent {
		t.Fatalf("switch after the drain: %d %s", w.Code, w.Body.String())
	}
	if n := f.queued(t, "old", sendSwitchRoot) + f.queued(t, "test", sendSwitchDest); n != 0 || len(f.sent) != 1 {
		t.Fatalf("queued %d sent %+v", n, f.sent)
	}
}

var errDestinationRejected = &platforms.UpstreamError{Status: http.StatusBadGateway, Message: "destination rejected the prompt"}
