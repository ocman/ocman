package acpbackend

import (
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	acp "github.com/coder/acp-go-sdk"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
)

// A form question carries the form's message and each field's description,
// marks optional fields so an empty answer leaves them unset, and offers free
// text only for open fields.
func TestElicitationKeepsFormContext(t *testing.T) {
	b, s := testInteractionTurn(t)
	form := testForm(`{"required":["branch"],"properties":{
		"branch":{"type":"string","title":"Branch","description":"Branch to ship","enum":["main","next"]},
		"label":{"type":"string","title":"Release label","description":"Name this release"},
		"target":{"type":"string","oneOf":[{"const":"dev","title":"Development"},{"const":"prod"}]}}}`)
	form.Message = "Configure the release."
	answer := startCallback(t, func() (acp.CreateElicitationResponse, error) {
		return b.elicit(s.turn.ctx, s, acpexec.ElicitationRequest{SessionID: fakeID, Form: form})
	})
	id := waitPrompt(t, b, true)["id"].(string)
	var pending []struct {
		Questions []struct {
			Question, Header           string
			Custom, Multiple, Optional bool
			Options                    []struct{ Label, Description string }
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
		custom, optional    bool
		labels              []string
	}{
		{"Branch", "Branch to ship", false, false, []string{"main", "next"}},
		{"Release label", "Name this release", true, true, nil},
		{"target", "", false, true, []string{"Development", "prod"}},
	} {
		q := questions[i]
		if !strings.Contains(q.Question, form.Message) || !strings.Contains(q.Question, want.header) ||
			!strings.Contains(q.Question, want.description) || q.Header != want.header || q.Custom != want.custom || q.Optional != want.optional || q.Multiple ||
			!slices.Equal(labels(i), want.labels) {
			t.Fatalf("question %d = %+v, want %+v", i, q, want)
		}
	}
	path := "/questions/" + id + "/reply"
	call(t, b, http.MethodPost, path, `{"Answers":[["main"],["v1"],["staging"]]}`, 400, nil)
	call(t, b, http.MethodPost, path, `{"Answers":[[],["v1"],["prod"]]}`, 400, nil)
	call(t, b, http.MethodPost, path, `{"Answers":[["next"],[],[]]}`, 204, nil)
	if got := answer(); got.Accept == nil || !maps.Equal(acceptedContent(t, got.Accept), map[string]any{"branch": "next"}) {
		t.Fatalf("native form result = %+v", got.Accept)
	}
}
