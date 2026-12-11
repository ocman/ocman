package backend

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/providerprotocol"
)

func TestParseModels(t *testing.T) {
	raw := []byte("\n" +
		"gemini-4-neon-high             Gemini 4 Neon (High)\n" +
		"gemini-4-neon-high             Duplicate Ignored\n" +
		"bare-model\n" +
		"bad\x1b[31m-line                Control Char Ignored\n" +
		"claude-sonnet-5-5-medium       Claude Sonnet 5.5 (Medium)\n")
	got := ParseModels(raw)
	if len(got) != 3 {
		t.Fatalf("len(ParseModels) = %d, want 3: %+v", len(got), got)
	}
	want := []struct{ id, name string }{
		{"gemini-4-neon-high", "Gemini 4 Neon (High)"},
		{"bare-model", "bare-model"},
		{"claude-sonnet-5-5-medium", "Claude Sonnet 5.5 (Medium)"},
	}
	for i, w := range want {
		if got[i].Provider != ModelProvider || got[i].ProviderName != ModelProviderName ||
			got[i].Model != w.id || got[i].ModelName != w.name || !got[i].IsAvailable {
			t.Errorf("model[%d] = %+v, want id=%q name=%q", i, got[i], w.id, w.name)
		}
	}
}

// agy 1.5.25 separates the columns with a tab.
func TestParseModelsTabSeparated(t *testing.T) {
	got := ParseModels([]byte("gemini-4-neon-high\tGemini 4 Neon (High)\n" +
		"claude-opus-5-5-low\tClaude Opus 5.5 (Low)\n" +
		"bad\x1b[31m-line\tControl Char Ignored\n"))
	if len(got) != 2 || got[0].Model != "gemini-4-neon-high" || got[0].ModelName != "Gemini 4 Neon (High)" ||
		got[1].Model != "claude-opus-5-5-low" || got[1].ModelName != "Claude Opus 5.5 (Low)" {
		t.Fatalf("ParseModels = %+v", got)
	}
}

func TestModelCatalogCachingAndErrors(t *testing.T) {
	var calls atomic.Int32
	failNext := atomic.Bool{}
	failNext.Store(true)
	cat := &ModelCatalog{
		list: func(_ context.Context, cli string) ([]byte, error) {
			calls.Add(1)
			if failNext.Load() {
				return nil, errors.New("not signed in")
			}
			return []byte(cli + "-model  Display Name\n"), nil
		},
	}

	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := cat.DirectoryCatalog(canceled, "agy"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled ctx err = %v, want context.Canceled", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("canceled call invoked list %d times", calls.Load())
	}

	if _, err := cat.DirectoryCatalog(t.Context(), "agy"); err == nil {
		t.Fatal("expected error on failing list")
	}
	failNext.Store(false)

	got, err := cat.DirectoryCatalog(t.Context(), "agy")
	if err != nil || got == nil || !got.LiveConnection || got.Models == nil || !got.Models.HasProviders || len(got.Models.Models) != 1 {
		t.Fatalf("DirectoryCatalog = %+v, %v", got, err)
	}
	if got.Models.Models[0].Model != "agy-model" {
		t.Fatalf("model = %+v", got.Models.Models[0])
	}
	// Cached hit should not invoke list again.
	if _, err := cat.DirectoryCatalog(t.Context(), "agy"); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls = %d, want 2 (1 failed + 1 cached)", calls.Load())
	}
	// Changing CLI path invalidates cache.
	got2, err := cat.DirectoryCatalog(t.Context(), "agy-other")
	if err != nil || got2.Models.Models[0].Model != "agy-other-model" {
		t.Fatalf("other cli = %+v, %v", got2, err)
	}
	if calls.Load() != 3 {
		t.Fatalf("calls = %d, want 3", calls.Load())
	}
}

func TestModelCatalogDoesNotCacheEmptyOutput(t *testing.T) {
	var calls atomic.Int32
	cat := &ModelCatalog{
		list: func(context.Context, string) ([]byte, error) {
			if calls.Add(1) == 1 {
				return []byte("   \n"), nil
			}
			return []byte("gemini-4-neon-high\tGemini 4 Neon (High)\n"), nil
		},
	}

	first, err := cat.DirectoryCatalog(t.Context(), "agy")
	if err != nil || first == nil || len(first.Models.Models) != 0 {
		t.Fatalf("first = %+v, %v", first, err)
	}
	second, err := cat.DirectoryCatalog(t.Context(), "agy")
	if err != nil || second == nil || len(second.Models.Models) != 1 || second.Models.Models[0].Model != "gemini-4-neon-high" {
		t.Fatalf("second = %+v, %v", second, err)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls = %d, want 2 (empty output must not be cached)", calls.Load())
	}
}

func TestModelCatalogIncludesStderrOnCommandFailure(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "fake-agy")
	script := "#!/bin/sh\necho 'not signed in' >&2\nexit 1\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	var cat ModelCatalog
	_, err := cat.DirectoryCatalog(t.Context(), bin)
	if err == nil || !strings.Contains(err.Error(), "not signed in") {
		t.Fatalf("err = %v, want stderr detail", err)
	}
}

func TestModelCatalogSingleflightCancellationIsolation(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	joined := make(chan struct{}, 2)
	doneA := make(chan struct{})
	var calls atomic.Int32
	cat := &ModelCatalog{
		joined: func() { joined <- struct{}{} },
		list: func(ctx context.Context, _ string) ([]byte, error) {
			calls.Add(1)
			close(started)
			select {
			case <-release:
				return []byte("gemini-4-neon-medium  Gemini 4 Neon (Medium)\n"), nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
	}

	ctxA, cancelA := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	var errA, errB error
	var gotB *platforms.DirectoryCatalog
	wg.Add(2)
	go func() {
		defer wg.Done()
		defer close(doneA)
		_, errA = cat.DirectoryCatalog(ctxA, "agy")
	}()
	<-started
	<-joined
	go func() {
		defer wg.Done()
		gotB, errB = cat.DirectoryCatalog(t.Context(), "agy")
	}()
	// Wait until caller B has joined the in-flight refresh, then cancel A and
	// prove A returns context.Canceled before releasing the loader.
	<-joined
	cancelA()
	<-doneA
	close(release)
	wg.Wait()

	if !errors.Is(errA, context.Canceled) {
		t.Fatalf("caller A err = %v, want context.Canceled", errA)
	}
	if errB != nil || gotB == nil || len(gotB.Models.Models) != 1 {
		t.Fatalf("caller B = %+v, %v", gotB, errB)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1", calls.Load())
	}
}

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
	if !cat.LiveConnection || cat.Models == nil || !cat.Models.HasProviders || len(cat.Models.Models) != 2 {
		t.Fatalf("catalog = %+v", cat)
	}
	if cat.Models.Models[0].Model != "gemini-4-neon-high" || cat.Models.Models[1].Model != "claude-sonnet-5-5-medium" {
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

func TestModelRejectionReturnsWithoutWaitingForSpoolRecovery(t *testing.T) {
	saved := settleRetry
	settleRetry = retryPolicy{base: 5 * time.Millisecond, max: 10 * time.Millisecond, escalate: 20 * time.Millisecond}
	t.Cleanup(func() { settleRetry = saved })

	opts := testOptions(t)
	installFakeAgent(t, opts)
	hash := sha256.Sum256([]byte(fakeID))
	spoolPath := filepath.Join(opts.Spool, hex.EncodeToString(hash[:])+".jsonl")
	t.Setenv("OCMAN_FAKE_AGY_BREAK_SPOOL", spoolPath)
	b, stop := testBackend(t, opts)
	defer stop()

	var created platforms.CreateSessionResponse
	call(t, b, http.MethodPost, "/sessions", `{}`, 200, &created)
	restored := false
	restore := func() {
		if restored {
			return
		}
		restored = true
		_ = os.Remove(spoolPath)
		_ = os.Rename(spoolPath+".moved", spoolPath)
	}
	defer restore()

	path := "/sessions/" + fakeID
	call(t, b, http.MethodPost, path+"/send", `{"Message":"fail model","Model":"bad-model"}`, 500, nil)

	deadline := time.Now().Add(5 * time.Second)
	for {
		var failure providerprotocol.Error
		call(t, b, http.MethodPost, path+"/send", `{"Message":"retry while stuck"}`, 409, &failure)
		if strings.Contains(failure.Message, "cannot persist") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("follow-up send never saw stuck-settlement conflict: %+v", failure)
		}
		time.Sleep(10 * time.Millisecond)
	}

	restore()
	waitStatus(t, b, db.StatusError)

	call(t, b, http.MethodPost, path+"/send", `{"Message":"retry after recovery","Model":"antigravity/gemini-4-neon-high"}`, 204, nil)
	waitStatus(t, b, db.StatusDone)
}
