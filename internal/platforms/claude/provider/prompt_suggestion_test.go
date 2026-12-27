package claudeprovider

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/promptsuggest"
	"github.com/ocman/ocman/internal/providerprotocol"
)

func (h *liveHarness) snapshotBody(id string) string {
	rec := httptest.NewRecorder()
	h.live.sup.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/sessions/"+id+"/snapshot", nil))
	return rec.Body.String()
}

// The CLI sends the suggestion after the result and idle state (2.1.358).
func TestPromptSuggestionFollowsTurnAndEndsWithTheNext(t *testing.T) {
	path := promptsuggest.Path(t.TempDir())
	if err := promptsuggest.Write(path, true); err != nil {
		t.Fatal(err)
	}
	h := startLive(t, writeFixture(t, `{"direction":"stdin","message":{"type":"user"}}
{"direction":"stdout","message":{"type":"result","subtype":"success","result":"done"}}
{"direction":"stdout","message":{"type":"prompt_suggestion","suggestion":" "}}
{"direction":"stdout","message":{"type":"prompt_suggestion","suggestion":" write the tests "}}
{"direction":"stdin","message":{"type":"user"}}
`), func(o *Options) { o.PromptSuggestionsPath = path })
	id := h.create(t)
	h.send(t, id, "hi")
	waitFor(t, "suggestion", func() bool { return strings.Contains(h.snapshotBody(id), `"text":"write the tests"`) })
	// The idle edge reaches the adapter on its own stream, maybe after the snapshot.
	waitFor(t, "the turn's idle edge", func() bool { _, _, idles := h.events.get(id); return idles > 0 })
	if _, _, idles := h.events.get(id); idles != 1 {
		t.Fatalf("idle edges = %d, want the turn settled once", idles)
	}
	h.send(t, id, "next")
	if body := h.snapshotBody(id); strings.Contains(body, providerprotocol.EventPromptSuggestion) {
		t.Fatalf("suggestion survived the next turn: %s", body)
	}
	// A suggestion for the earlier turn that arrives now is stale.
	h.live.mu.Lock()
	p := h.live.procs[id]
	h.live.mu.Unlock()
	h.live.suggestPrompt(p, []byte(`{"suggestion":"stale"}`))
	if body := h.snapshotBody(id); strings.Contains(body, "stale") {
		t.Fatalf("stale suggestion published: %s", body)
	}
}

func TestPromptSuggestionsAreRequestedOnlyWhenEnabled(t *testing.T) {
	l := &live{}
	if _, set := l.initializeRequest(false)["promptSuggestions"]; set {
		t.Fatal("suggestions requested while off")
	}
	if l.initializeRequest(true)["promptSuggestions"] != true {
		t.Fatal("suggestions not requested while on")
	}
}

func TestChangedSuggestionSettingRestartsIdleChild(t *testing.T) {
	path := promptsuggest.Path(t.TempDir())
	h := startLive(t, writeFixture(t, `{"direction":"stdin","message":{"type":"user"}}
{"direction":"stdout","message":{"type":"result","subtype":"success","result":"done"}}
`), func(o *Options) { o.PromptSuggestionsPath = path })
	id := h.create(t)
	child := func() (seq uint64, suggest bool) {
		h.live.mu.Lock()
		defer h.live.mu.Unlock()
		if p := h.live.procs[id]; p != nil {
			return p.seq, p.suggest
		}
		return 0, false
	}
	h.send(t, id, "hi")
	waitFor(t, "first turn", func() bool { _, _, n := h.events.get(id); return n == 1 })
	if seq, suggest := child(); seq != 1 || suggest {
		t.Fatalf("first child = %d, suggest %v", seq, suggest)
	}
	if err := promptsuggest.Write(path, true); err != nil {
		t.Fatal(err)
	}
	h.send(t, id, "again")
	waitFor(t, "a child that suggests", func() bool { seq, suggest := child(); return seq == 2 && suggest })
}

// A background task pins the child, so it outlives an opt-out.
func TestPromptSuggestionIsDroppedAfterOptOut(t *testing.T) {
	path := promptsuggest.Path(t.TempDir())
	h := startLive(t, writeFixture(t, `{"direction":"stdin","message":{"type":"user"}}
{"direction":"stdout","message":{"type":"result","subtype":"success","result":"done"}}
`), func(o *Options) { o.PromptSuggestionsPath = path })
	set := func(enabled bool) {
		t.Helper()
		if err := promptsuggest.Write(path, enabled); err != nil {
			t.Fatal(err)
		}
	}
	set(true)
	id := h.create(t)
	h.send(t, id, "hi")
	waitFor(t, "first turn", func() bool { _, _, n := h.events.get(id); return n == 1 })
	h.live.mu.Lock()
	p := h.live.procs[id]
	h.live.mu.Unlock()
	set(false)
	h.live.suggestPrompt(p, []byte(`{"suggestion":"after opt-out"}`))
	if body := h.snapshotBody(id); strings.Contains(body, "after opt-out") {
		t.Fatalf("suggestion published after opt-out: %s", body)
	}
	set(true)
	h.live.suggestPrompt(p, []byte(`{"suggestion":"opted in"}`))
	if body := h.snapshotBody(id); !strings.Contains(body, "opted in") {
		t.Fatalf("suggestion missing while opted in: %s", body)
	}
}
