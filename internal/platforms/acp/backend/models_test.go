package acpbackend

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

func TestBackendCatalogEndpoint(t *testing.T) {
	opts := testOptions(t)
	installFakeAgent(t, opts)
	b, stop := testBackend(t, opts)
	defer stop()

	t.Setenv("OCMAN_FAKE_AGY_MODELS_ERROR", "1")
	call(t, b, http.MethodGet, "/catalog", "", 500, nil)

	t.Setenv("OCMAN_FAKE_AGY_MODELS_ERROR", "0")
	var cat platforms.DirectoryCatalog
	call(t, b, http.MethodGet, "/catalog", "", 200, &cat)
	if !cat.LiveConnection || cat.Models == nil || !cat.Models.HasProviders || len(cat.Models.Models) != 4 {
		t.Fatalf("catalog = %+v", cat)
	}
	if m := cat.Models.Models; m[0].Model != "gemini-4-neon" || m[1].Model != "claude-sonnet-5-5" ||
		m[2].Model != "gemini-4-neon-high" || !m[2].Hidden || m[3].Model != "claude-sonnet-5-5-medium" || !m[3].Hidden {
		t.Fatalf("models = %+v", cat.Models.Models)
	}
}

func TestModelSelectionOnCreateAndSend(t *testing.T) {
	opts := testOptions(t)
	installFakeAgent(t, opts)
	b, stop := testBackend(t, opts)
	defer stop()

	var created platforms.CreateSessionResponse
	call(t, b, http.MethodPost, "/sessions", `{"Creation":{"Model":"antigravity/gemini-4-neon-high"}}`, 200, &created)
	if created.ID != fakeID {
		t.Fatalf("created = %+v", created)
	}
	// Creation binds the model without calling SetConfigOption before the
	// binding is persisted, so a bad model cannot strand native allocation.
	if _, err := os.Stat(filepath.Join(opts.Dir, "selected-model")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("selected-model should not be written during create: %v", err)
	}

	path := "/sessions/" + fakeID
	// First send omitting Model applies the bound creation model.
	call(t, b, http.MethodPost, path+"/send", `{"Message":"hello"}`, 204, nil)
	waitStatus(t, b, db.StatusDone)
	selected, err := os.ReadFile(filepath.Join(opts.Dir, "selected-model"))
	if err != nil || string(selected) != "gemini-4-neon-high" {
		t.Fatalf("selected-model after first send = %q, %v", selected, err)
	}

	// Explicit model on send overrides the bound creation model.
	call(t, b, http.MethodPost, path+"/send", `{"Message":"override","Model":"antigravity/claude-sonnet-5-5-medium"}`, 204, nil)
	waitStatus(t, b, db.StatusDone)
	selected, err = os.ReadFile(filepath.Join(opts.Dir, "selected-model"))
	if err != nil || string(selected) != "claude-sonnet-5-5-medium" {
		t.Fatalf("selected-model after override = %q, %v", selected, err)
	}

	// Model configuration failure after admission settles the turn with error,
	// returns an error to the caller without prompting, and allows retrying the
	// same prompt with a valid model.
	call(t, b, http.MethodPost, path+"/send", `{"Message":"fail model","Model":"bad-model"}`, 500, nil)
	waitStatus(t, b, db.StatusError)
	call(t, b, http.MethodPost, path+"/send", `{"Message":"fail model","Model":"antigravity/gemini-4-neon-high"}`, 204, nil)
	waitStatus(t, b, db.StatusDone)
	selected, err = os.ReadFile(filepath.Join(opts.Dir, "selected-model"))
	if err != nil || string(selected) != "gemini-4-neon-high" {
		t.Fatalf("selected-model after retry = %q, %v", selected, err)
	}
}

type failingHistory struct{ err error }

func (h *failingHistory) HistorySnapshot(context.Context, string) (*db.HistorySnapshot, error) {
	if h.err != nil {
		return nil, h.err
	}
	return &db.HistorySnapshot{}, nil
}

func TestRefusedSendDoesNotMutateModel(t *testing.T) {
	opts := testOptions(t)
	installFakeAgent(t, opts)
	b, stop := testBackend(t, opts)
	defer stop()

	// Create a non-fresh restored session with unreadable history and no anchor.
	b.sessions[fakeID] = &session{id: fakeID, dir: opts.Dir, created: 1, status: db.StatusDone}
	history := &failingHistory{err: errors.New("unreadable history")}
	b.history = history

	path := "/sessions/" + fakeID
	call(t, b, http.MethodPost, path+"/send", `{"Message":"rejected","Model":"antigravity/claude-sonnet-5-5-medium"}`, 409, nil)
	if _, err := os.Stat(filepath.Join(opts.Dir, "selected-model")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("refused send mutated ACP model: %v", err)
	}

	// Once history recovers, a send omitting Model must not inherit the refused send's model.
	history.err = nil
	call(t, b, http.MethodPost, path+"/send", `{"Message":"accepted"}`, 204, nil)
	waitStatus(t, b, db.StatusDone)
	if _, err := os.Stat(filepath.Join(opts.Dir, "selected-model")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("accepted send without model inherited refused send model: %v", err)
	}
}

// A rejected model fails the send and settles its turn, so the next send is
// accepted.
func TestModelRejectionSettlesTurn(t *testing.T) {
	opts := testOptions(t)
	installFakeAgent(t, opts)
	b, stop := testBackend(t, opts)
	defer stop()

	var created platforms.CreateSessionResponse
	call(t, b, http.MethodPost, "/sessions", `{}`, 200, &created)
	path := "/sessions/" + fakeID
	call(t, b, http.MethodPost, path+"/send", `{"Message":"fail model","Model":"bad-model"}`, 500, nil)
	waitStatus(t, b, db.StatusError)
	call(t, b, http.MethodPost, path+"/send", `{"Message":"retry","Model":"antigravity/gemini-4-neon-high"}`, 204, nil)
	waitStatus(t, b, db.StatusDone)
}
func TestReasoningSelectionOnCreateAndSend(t *testing.T) {
	opts := testOptions(t)
	installFakeAgent(t, opts)
	b, stop := testBackend(t, opts)
	defer stop()

	call(t, b, http.MethodPost, "/sessions", `{"Creation":{"Model":"antigravity/claude-sonnet-5-5","Reasoning":"turbo"}}`, 501, nil)
	var created platforms.CreateSessionResponse
	call(t, b, http.MethodPost, "/sessions", `{"Creation":{"Model":"antigravity/gemini-4-neon","Reasoning":"high"}}`, 200, &created)

	path := "/sessions/" + created.ID
	selected := func() string {
		t.Helper()
		waitStatus(t, b, db.StatusDone)
		data, err := os.ReadFile(filepath.Join(opts.Dir, "selected-model"))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	call(t, b, http.MethodPost, path+"/send", `{"Message":"hello"}`, 204, nil)
	if got := selected(); got != "gemini-4-neon-high" {
		t.Fatalf("creation level = %q", got)
	}
	call(t, b, http.MethodPost, path+"/send", `{"Message":"again","Model":"antigravity/claude-sonnet-5-5","Reasoning":"medium"}`, 204, nil)
	if got := selected(); got != "claude-sonnet-5-5-medium" {
		t.Fatalf("send level = %q", got)
	}
	call(t, b, http.MethodPost, path+"/send", `{"Message":"default","Model":"antigravity/claude-sonnet-5-5"}`, 204, nil)
	if got := selected(); got != "claude-sonnet-5-5-medium" {
		t.Fatalf("default level = %q", got)
	}
	call(t, b, http.MethodPost, path+"/send", `{"Message":"bad","Model":"antigravity/gemini-4-neon","Reasoning":"low"}`, 501, nil)
}
