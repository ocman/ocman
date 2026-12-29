package claudeprovider

import (
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/claude/provider/claudetest"
)

func TestDirectoryCatalogReasoningEffort(t *testing.T) {
	response := `{"subtype":"success","request_id":"ocman-initialize","response":{"models":[` +
		`{"value":"opus","resolvedModel":"claude-opus-4-7","displayName":"Claude Opus 4.7","description":"Most capable","supportsEffort":true,"supportedEffortLevels":["low","medium","high","xhigh","max"]},` +
		`{"value":"sonnet","resolvedModel":"sonnet","displayName":"Claude Sonnet","supportsEffort":true,"supportedEffortLevels":["low","medium","high"]},` +
		`{"value":"haiku","displayName":"Claude Haiku","supportsEffort":false}]}}`
	h := serveLive(t, initFixture(t, response), nil)
	for range 2 { // The cached catalog must keep the same effort options.
		cat, err := h.adapter.LiveDirectoryCatalog(t.Context(), platforms.DirectoryCatalogRequest{Directory: h.dir})
		if err != nil {
			t.Fatal(err)
		}
		for _, model := range []string{"opus", "claude-opus-4-7", "sonnet", "haiku"} {
			i := slices.IndexFunc(cat.Models.Models, func(m platforms.SessionModel) bool { return m.Model == model })
			if i < 0 {
				t.Fatalf("catalog misses %s: %+v", model, cat.Models.Models)
			}
			entry := cat.Models.Models[i]
			// Only the resolved alias is hidden; the hint follows the model.
			if entry.Hidden != (model == "claude-opus-4-7") || (entry.Description == "Most capable") != (model == "opus" || model == "claude-opus-4-7") {
				t.Fatalf("%s hidden=%v description=%q", model, entry.Hidden, entry.Description)
			}
			want := []string{"low", "medium", "high", "xhigh", "max"}
			switch model {
			case "sonnet":
				want = want[:3]
			case "haiku":
				want = nil
			}
			if !slices.Equal(entry.Reasoning, want) {
				t.Fatalf("%s reasoning = %v, want %v", model, entry.Reasoning, want)
			}
		}
	}
}

func TestReasoningEffortReachesClaude(t *testing.T) {
	h := startLive(t, claudetest.Fixture("plain.jsonl"), nil)
	id := h.create(t)
	for i, effort := range []string{"low", "high", ""} {
		req := platforms.SendMessageRequest{SessionID: id, Message: "hi", Model: "anthropic/opus", Reasoning: effort}
		var err error
		if i == 1 {
			err = h.adapter.ExecuteCommand(t.Context(), platforms.ExecuteCommandRequest{SessionID: id, Command: "review", Model: req.Model, Reasoning: effort})
		} else {
			err = h.adapter.SendMessage(t.Context(), req)
		}
		if err != nil {
			t.Fatal(err)
		}
		waitFor(t, "turn idle", func() bool { _, _, n := h.events.get(id); return n == i+1 })
		args := h.launchArgs(t)
		j := slices.Index(args, "--effort")
		if effort == "" {
			if j >= 0 {
				t.Fatalf("default effort should omit --effort: %q", args)
			}
		} else if j < 0 || j+1 >= len(args) || args[j+1] != effort {
			t.Fatalf("effort %s missing from launch args: %q", effort, args)
		}
	}
}

// Plugin follow-ups name no effort but preserve the session's selections.
func TestPreservedSelectionsKeepReasoningEffort(t *testing.T) {
	plain, err := os.ReadFile(claudetest.Fixture("plain.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	// One process answers several turns.
	h := startLive(t, writeFixture(t, strings.Repeat(string(plain), 3)), nil)
	id := h.create(t)
	send := func(n int, req platforms.SendMessageRequest) []string {
		t.Helper()
		req.SessionID, req.Message = id, "hi"
		if err := h.adapter.SendMessage(t.Context(), req); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "turn idle", func() bool { _, _, got := h.events.get(id); return got == n })
		return h.launchArgs(t)
	}
	process := func() *proc {
		h.live.mu.Lock()
		defer h.live.mu.Unlock()
		return h.live.procs[id]
	}
	send(1, platforms.SendMessageRequest{Model: "anthropic/opus", Reasoning: "low"})
	first := process()
	// A turn refused by a drain never ran, so its effort must not stick.
	post := func(path string) string {
		rec := httptest.NewRecorder()
		h.live.sup.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, nil))
		return rec.Body.String()
	}
	waitFor(t, "drain", func() bool { return strings.Contains(post("/drain-idle?token=t"), `"idle":true`) })
	if err := h.live.turn(t.Context(), id, "hi", nil, "anthropic/opus", "high", false); err == nil {
		t.Fatal("a draining supervisor admitted a turn")
	}
	post("/resume?token=t")
	send(2, platforms.SendMessageRequest{PreserveSelections: true})
	if process() != first {
		t.Fatal("a preserved effort restarted Claude")
	}
	// An idle child can be evicted; the next launch needs the effort again.
	h.live.mu.Lock()
	h.live.stopLocked(first)
	h.live.mu.Unlock()
	args := send(3, platforms.SendMessageRequest{PreserveSelections: true})
	if i := slices.Index(args, "--effort"); i < 0 || i+1 >= len(args) || args[i+1] != "low" {
		t.Fatalf("relaunch lost the effort: %q", args)
	}
	// The composer's default still clears it, also for later preserved turns.
	send(4, platforms.SendMessageRequest{Model: "anthropic/opus"})
	if args := send(5, platforms.SendMessageRequest{PreserveSelections: true}); slices.Contains(args, "--effort") {
		t.Fatalf("cleared effort came back: %q", args)
	}
}
