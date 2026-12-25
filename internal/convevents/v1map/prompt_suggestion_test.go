package v1map

import (
	"testing"

	"github.com/ocman/ocman/internal/convevents"
	"github.com/ocman/ocman/internal/providerprotocol"
)

func TestPromptSuggestionStaysInItsSession(t *testing.T) {
	m := New(Options{SessionID: "s"})
	frame := func(id string) []convevents.Event {
		e := providerprotocol.PromptSuggestion{SessionID: id, Text: "commit"}.Event()
		return m.Map(Frame{Data: mustMarshal(e)}).Events
	}
	if got := frame("s"); len(got) != 1 || got[0] != (convevents.PromptSuggested{Text: "commit"}) {
		t.Fatalf("own = %+v", got)
	}
	if got := frame("child"); len(got) != 0 {
		t.Fatalf("another session's suggestion leaked: %+v", got)
	}
}
