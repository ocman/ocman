package backend

import (
	"context"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
)

// A form question carries the form's message and each field's description,
// lets optional fields be skipped and offers free text only for open fields.
func TestElicitationKeepsFormContext(t *testing.T) {
	b, s := testInteractionTurn(t)
	form := testForm(`{"required":["branch"],"properties":{
		"branch":{"type":"string","title":"Branch","description":"Branch to ship","enum":["main","next"]},
		"label":{"type":"string","title":"Release label","description":"Name this release"},
		"target":{"type":"string","oneOf":[{"const":"dev","title":"Development"},{"const":"prod"}]}}}`)
	form.Message = "Configure the release."
	answer := startCallback(t, func() (acp.UnstableCreateElicitationResponse, error) {
		return b.elicit(s.turn.ctx, s, acpexec.ElicitationRequest{SessionID: fakeID, Form: form})
	})
	id := waitPrompt(t, b, true)["id"].(string)
	var pending []struct {
		Questions []struct {
			Question, Header string
			Custom, Multiple bool
			Options          []struct{ Label, Description string }
		}
	}
	call(t, b, http.MethodGet, "/questions?sessionID="+fakeID, "", 200, &pending)
	questions := pending[0].Questions
	labels := func(i int) []string {
		var out []string
		for _, o := range questions[i].Options {
			out = append(out, o.Label)
		}
		return out
	}
	for i, want := range []struct {
		header, description string
		custom              bool
		labels              []string
	}{
		{"Branch", "Branch to ship", false, []string{"main", "next"}},
		{"Release label", "Name this release", true, []string{skipLabel}},
		{"target", "", false, []string{"Development", "prod", skipLabel}},
	} {
		q := questions[i]
		if !strings.Contains(q.Question, form.Message) || !strings.Contains(q.Question, want.header) ||
			!strings.Contains(q.Question, want.description) || q.Header != want.header || q.Custom != want.custom || q.Multiple ||
			!slices.Equal(labels(i), want.labels) {
			t.Fatalf("question %d = %+v, want %+v", i, q, want)
		}
	}
	path := "/questions/" + id + "/reply"
	call(t, b, http.MethodPost, path, `{"Answers":[["main"],["v1"],["staging"]]}`, 400, nil)
	call(t, b, http.MethodPost, path, `{"Answers":[["`+skipLabel+`"],["v1"],["prod"]]}`, 400, nil)
	call(t, b, http.MethodPost, path, `{"Answers":[["next"],["`+skipLabel+`"],["`+skipLabel+`"]]}`, 204, nil)
	if got := answer(); got.Accept == nil || !maps.Equal(got.Accept.Content, map[string]any{"branch": "next"}) {
		t.Fatalf("native form result = %+v", got.Accept)
	}
}

// A choice that reads like the skip option would make the answer ambiguous.
func TestElicitationCancelsChoicesNamedLikeSkip(t *testing.T) {
	b, s := testInteractionTurn(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	form := testForm(`{"properties":{"choice":{"type":"string","enum":["` + skipLabel + `","other"]}}}`)
	got, err := b.elicit(ctx, s, acpexec.ElicitationRequest{SessionID: fakeID, Form: form})
	if err != nil || got.Cancel == nil || ctx.Err() != nil {
		t.Fatalf("expected immediate native cancellation, got %+v, %v", got, err)
	}
}
