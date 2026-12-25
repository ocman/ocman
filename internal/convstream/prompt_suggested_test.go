package convstream

import (
	"testing"

	"github.com/ocman/ocman/internal/convevents"
	"github.com/ocman/ocman/internal/db"
)

func TestSuggestedPromptIsRestatedUntilTheNextTurn(t *testing.T) {
	h := newTestHub(t, Options{})
	src := newFakeSource()
	src.seed = Seed{Status: &convevents.SessionStatusEvent{Status: db.StatusDone}}
	sub := subscribe(t, h, bareSource{src}, "")
	sink := nextSink(t, src)
	overlay := func() string {
		t.Helper()
		return decode(t, subscribe(t, h, bareSource{src}, "").Hello.frame).Event.(convevents.StreamHello).Overlay.SuggestedPrompt
	}
	sink.Emit(convevents.PromptSuggested{Text: "run the tests"}, Meta{})
	sink.Emit(convevents.PromptSuggested{Text: "run the tests"}, Meta{}) // a snapshot restates it
	if got := decodeAll(t, drain(sub)); len(got) != 1 || got[0].Event.(convevents.PromptSuggested).Text != "run the tests" {
		t.Fatalf("frames = %+v", got)
	}
	if got := overlay(); got != "run the tests" {
		t.Fatalf("overlay = %q", got)
	}
	sink.Emit(convevents.SessionStatusEvent{Status: db.StatusBusy}, Meta{})
	if got := overlay(); got != "" {
		t.Fatalf("overlay during the next turn = %q", got)
	}
}
