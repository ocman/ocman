package backend

import (
	"maps"
	"net/http"
	"slices"
	"testing"

	acp "github.com/coder/acp-go-sdk"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
)

type pendingQuestion struct {
	Questions []struct {
		Custom  bool
		Options []struct{ Label string }
	}
}

func optionLabels(q pendingQuestion, i int) []string {
	var out []string
	for _, o := range q.Questions[i].Options {
		out = append(out, o.Label)
	}
	return out
}

// Free text is never read as omission, even when it reads like the skip
// option: an optional open field is kept verbatim and left unset only by an
// empty answer.
func TestElicitationKeepsFreeTextNamedLikeSkip(t *testing.T) {
	b, s := testInteractionTurn(t)
	form := testForm(`{"properties":{"label":{"type":"string"},"note":{"type":"string"}}}`)
	answer := startCallback(t, func() (acp.UnstableCreateElicitationResponse, error) {
		return b.elicit(s.turn.ctx, s, acpexec.ElicitationRequest{SessionID: fakeID, Form: form})
	})
	id := waitPrompt(t, b, true)["id"].(string)
	var pending []pendingQuestion
	call(t, b, http.MethodGet, "/questions?sessionID="+fakeID, "", 200, &pending)
	for i, q := range pending[0].Questions {
		if !q.Custom || len(q.Options) != 0 {
			t.Fatalf("open question %d offers options %v", i, optionLabels(pending[0], i))
		}
	}
	call(t, b, http.MethodPost, "/questions/"+id+"/reply", `{"Answers":[["`+skipLabel+`"],[]]}`, 204, nil)
	if got := answer(); got.Accept == nil || !maps.Equal(got.Accept.Content, map[string]any{"label": skipLabel}) {
		t.Fatalf("native form result = %+v", got.Accept)
	}
}

// A choice that reads like the skip option stays a choice, and the skip
// option takes a label no choice carries.
func TestElicitationDisambiguatesSkipFromChoices(t *testing.T) {
	b, s := testInteractionTurn(t)
	form := testForm(`{"properties":{"choice":{"type":"string","enum":["` + skipLabel + `","` + skipLabel + ` (2)","other"]}}}`)
	answer := startCallback(t, func() (acp.UnstableCreateElicitationResponse, error) {
		return b.elicit(s.turn.ctx, s, acpexec.ElicitationRequest{SessionID: fakeID, Form: form})
	})
	id := waitPrompt(t, b, true)["id"].(string)
	var pending []pendingQuestion
	call(t, b, http.MethodGet, "/questions?sessionID="+fakeID, "", 200, &pending)
	labels := optionLabels(pending[0], 0)
	if len(labels) != 4 || pending[0].Questions[0].Custom || !slices.Equal(labels[:3], []string{skipLabel, skipLabel + " (2)", "other"}) {
		t.Fatalf("options = %v", labels)
	}
	skip := labels[3]
	if skip == skipLabel || skip == skipLabel+" (2)" || skip == "other" {
		t.Fatalf("skip option %q collides with a choice", skip)
	}
	path := "/questions/" + id + "/reply"
	call(t, b, http.MethodPost, path, `{"Answers":[["free text"]]}`, 400, nil)
	call(t, b, http.MethodPost, path, `{"Answers":[["`+skipLabel+`"]]}`, 204, nil)
	if got := answer(); got.Accept == nil || !maps.Equal(got.Accept.Content, map[string]any{"choice": skipLabel}) {
		t.Fatalf("native form result = %+v", got.Accept)
	}
}

// The disambiguated skip option still leaves the field unset.
func TestElicitationDisambiguatedSkipOmitsField(t *testing.T) {
	b, s := testInteractionTurn(t)
	form := testForm(`{"properties":{"choice":{"type":"string","enum":["` + skipLabel + `","other"]}}}`)
	answer := startCallback(t, func() (acp.UnstableCreateElicitationResponse, error) {
		return b.elicit(s.turn.ctx, s, acpexec.ElicitationRequest{SessionID: fakeID, Form: form})
	})
	id := waitPrompt(t, b, true)["id"].(string)
	var pending []pendingQuestion
	call(t, b, http.MethodGet, "/questions?sessionID="+fakeID, "", 200, &pending)
	labels := optionLabels(pending[0], 0)
	if len(labels) != 3 {
		t.Fatalf("options = %v", labels)
	}
	call(t, b, http.MethodPost, "/questions/"+id+"/reply", `{"Answers":[["`+labels[2]+`"]]}`, 204, nil)
	if got := answer(); got.Accept == nil || len(got.Accept.Content) != 0 {
		t.Fatalf("native form result = %+v", got.Accept)
	}
}
