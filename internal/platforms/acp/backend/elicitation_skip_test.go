package acpbackend

import (
	"maps"
	"net/http"
	"testing"

	acp "github.com/coder/acp-go-sdk"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
)

type pendingQuestion struct {
	Questions []struct {
		Custom, Optional bool
		Options          []struct{ Label string }
	}
}

func optionLabels(q pendingQuestion, i int) []string {
	var out []string
	for _, o := range q.Questions[i].Options {
		out = append(out, o.Label)
	}
	return out
}

// Optional fields are skipped structurally, by an empty answer. No text is
// reserved: free text that reads like a skip is kept verbatim.
func TestElicitationKeepsFreeTextNamedLikeSkip(t *testing.T) {
	b, s := testInteractionTurn(t)
	form := testForm(`{"properties":{"label":{"type":"string"},"note":{"type":"string"}}}`)
	answer := startCallback(t, func() (acp.CreateElicitationResponse, error) {
		return b.elicit(s.turn.ctx, s, acpexec.ElicitationRequest{SessionID: fakeID, Form: form})
	})
	id := waitPrompt(t, b, true)["id"].(string)
	var pending []pendingQuestion
	call(t, b, http.MethodGet, "/questions?sessionID="+fakeID, "", 200, &pending)
	for i, q := range pending[0].Questions {
		if !q.Custom || !q.Optional || len(q.Options) != 0 {
			t.Fatalf("optional open question %d = %+v", i, q)
		}
	}
	call(t, b, http.MethodPost, "/questions/"+id+"/reply", `{"Answers":[["Leave unset"],[]]}`, 204, nil)
	if got := answer(); got.Accept == nil || !maps.Equal(acceptedContent(t, got.Accept), map[string]any{"label": "Leave unset"}) {
		t.Fatalf("native form result = %+v", got.Accept)
	}
}

// An optional closed field offers only its choices, so a choice that reads
// like a skip stays a choice.
func TestElicitationKeepsChoiceNamedLikeSkip(t *testing.T) {
	b, s := testInteractionTurn(t)
	form := testForm(`{"properties":{"choice":{"type":"string","enum":["Leave unset","other"]}}}`)
	answer := startCallback(t, func() (acp.CreateElicitationResponse, error) {
		return b.elicit(s.turn.ctx, s, acpexec.ElicitationRequest{SessionID: fakeID, Form: form})
	})
	id := waitPrompt(t, b, true)["id"].(string)
	var pending []pendingQuestion
	call(t, b, http.MethodGet, "/questions?sessionID="+fakeID, "", 200, &pending)
	q := pending[0].Questions[0]
	if labels := optionLabels(pending[0], 0); len(labels) != 2 || q.Custom || !q.Optional {
		t.Fatalf("question = %+v", q)
	}
	path := "/questions/" + id + "/reply"
	call(t, b, http.MethodPost, path, `{"Answers":[["free text"]]}`, 400, nil)
	call(t, b, http.MethodPost, path, `{"Answers":[["Leave unset"]]}`, 204, nil)
	if got := answer(); got.Accept == nil || !maps.Equal(acceptedContent(t, got.Accept), map[string]any{"choice": "Leave unset"}) {
		t.Fatalf("native form result = %+v", got.Accept)
	}
}

// An empty answer leaves an optional closed field unset.
func TestElicitationEmptyAnswerOmitsClosedField(t *testing.T) {
	b, s := testInteractionTurn(t)
	form := testForm(`{"properties":{"choice":{"type":"string","enum":["one","other"]}}}`)
	answer := startCallback(t, func() (acp.CreateElicitationResponse, error) {
		return b.elicit(s.turn.ctx, s, acpexec.ElicitationRequest{SessionID: fakeID, Form: form})
	})
	id := waitPrompt(t, b, true)["id"].(string)
	call(t, b, http.MethodPost, "/questions/"+id+"/reply", `{"Answers":[[]]}`, 204, nil)
	if got := answer(); got.Accept == nil || len(got.Accept.Content) != 0 {
		t.Fatalf("native form result = %+v", got.Accept)
	}
}
