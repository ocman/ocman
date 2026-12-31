package antigravitycatalog

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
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
		run: func(_ context.Context, cli string) ([]byte, error) {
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
		run: func(context.Context, string) ([]byte, error) {
			if calls.Add(1) == 1 {
				return []byte("   \n"), nil
			}
			return []byte("gemini-4-neon\tGemini 4 Neon\n"), nil
		},
	}

	first, err := cat.DirectoryCatalog(t.Context(), "agy")
	if err != nil || first == nil || len(first.Models.Models) != 0 {
		t.Fatalf("first = %+v, %v", first, err)
	}
	second, err := cat.DirectoryCatalog(t.Context(), "agy")
	if err != nil || second == nil || len(second.Models.Models) != 1 || second.Models.Models[0].Model != "gemini-4-neon" {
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
		run: func(ctx context.Context, _ string) ([]byte, error) {
			calls.Add(1)
			close(started)
			select {
			case <-release:
				return []byte("gemini-4-neon  Gemini 4 Neon\n"), nil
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

// Output of agy 1.5.25 `models`: levels arrive unordered, and the
// orchestrators' parenthesised suffixes are not efforts.
const agyModels = "gemini-4-neon-high\tGemini 4 Neon (High)\n" +
	"gemini-4-neon-xhigh\tGemini 4 Neon (XHigh)\n" +
	"gemini-4-neon-medium\tGemini 4 Neon (Medium)\n" +
	"gemini-4-neon-low\tGemini 4 Neon (Low)\n" +
	"gemini-pro-orchestrator-neon\tOrchestrator (Neon)\n" +
	"gemini-pro-orchestrator\tOrchestrator (Carbon)\n" +
	"claude-opus-5-5-low\tClaude Opus 5.5 (Low)\n" +
	"claude-opus-5-5-high\tClaude Opus 5.5 (High)\n" +
	"mislabeled-high\tMislabeled (Low)\n"

func TestGroupEffortsFoldsLevelsIntoReasoning(t *testing.T) {
	got := GroupEfforts(ParseModels([]byte(agyModels)))
	type entry struct {
		id, name  string
		reasoning []string
		hidden    bool
	}
	want := []entry{
		{"gemini-4-neon", "Gemini 4 Neon", []string{"low", "medium", "high", "xhigh"}, false},
		{"gemini-pro-orchestrator-neon", "Orchestrator (Neon)", nil, false},
		{"gemini-pro-orchestrator", "Orchestrator (Carbon)", nil, false},
		{"claude-opus-5-5", "Claude Opus 5.5", []string{"low", "high"}, false},
		{"mislabeled-high", "Mislabeled (Low)", nil, false},
		{"gemini-4-neon-high", "Gemini 4 Neon (High)", nil, true},
		{"gemini-4-neon-xhigh", "Gemini 4 Neon (XHigh)", nil, true},
		{"gemini-4-neon-medium", "Gemini 4 Neon (Medium)", nil, true},
		{"gemini-4-neon-low", "Gemini 4 Neon (Low)", nil, true},
		{"claude-opus-5-5-low", "Claude Opus 5.5 (Low)", nil, true},
		{"claude-opus-5-5-high", "Claude Opus 5.5 (High)", nil, true},
	}
	if len(got) != len(want) {
		t.Fatalf("GroupEfforts = %+v", got)
	}
	for i, w := range want {
		g := got[i]
		if g.Model != w.id || g.ModelName != w.name || !slices.Equal(g.Reasoning, w.reasoning) || g.Hidden != w.hidden ||
			g.Provider != ModelProvider || !g.IsAvailable {
			t.Errorf("model[%d] = %+v, want %+v", i, g, w)
		}
	}
}

func TestResolveModel(t *testing.T) {
	cat := &ModelCatalog{run: func(context.Context, string) ([]byte, error) { return []byte(agyModels), nil }}
	for _, tc := range []struct {
		model, level, want string
		err                error
	}{
		{"gemini-4-neon", "low", "gemini-4-neon-low", nil},
		{"gemini-4-neon", "", "gemini-4-neon-medium", nil},
		{"claude-opus-5-5", "", "claude-opus-5-5-low", nil},
		{"gemini-4-neon-high", "low", "gemini-4-neon-low", nil},
		{"gemini-4-neon-high", "", "gemini-4-neon-high", nil},
		{"gemini-pro-orchestrator-neon", "", "gemini-pro-orchestrator-neon", nil},
		{"unknown-model", "", "unknown-model", nil},
		{"", "", "", nil},
		{"claude-opus-5-5", "medium", "", platforms.ErrUnsupported},
		{"gemini-pro-orchestrator", "high", "", platforms.ErrUnsupported},
		{"gemini-4-neon", "turbo", "", platforms.ErrUnsupported},
		{"", "high", "", platforms.ErrUnsupported},
	} {
		got, err := cat.ResolveModel(t.Context(), "agy", tc.model, tc.level)
		if got != tc.want || !errors.Is(err, tc.err) {
			t.Errorf("ResolveModel(%q, %q) = %q, %v; want %q, %v", tc.model, tc.level, got, err, tc.want, tc.err)
		}
	}

	failing := &ModelCatalog{run: func(context.Context, string) ([]byte, error) { return nil, errors.New("offline") }}
	if got, err := failing.ResolveModel(t.Context(), "agy", "gemini-4-neon-high", ""); got != "gemini-4-neon-high" || err != nil {
		t.Errorf("unlisted catalog without level = %q, %v", got, err)
	}
	if _, err := failing.ResolveModel(t.Context(), "agy", "gemini-4-neon", "high"); err == nil {
		t.Error("unlisted catalog with level succeeded")
	}
}

func TestModelCatalogKeepsListUntilInvalidated(t *testing.T) {
	var calls atomic.Int32
	cat := &ModelCatalog{run: func(context.Context, string) ([]byte, error) {
		calls.Add(1)
		return []byte(agyModels), nil
	}}
	for range 3 {
		if _, err := cat.DirectoryCatalog(t.Context(), "agy"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := cat.ResolveModel(t.Context(), "agy", "antigravity/gemini-4-neon", "low"); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls before invalidation = %d, want 1", calls.Load())
	}
	cat.Invalidate()
	if _, err := cat.DirectoryCatalog(t.Context(), "agy"); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls after invalidation = %d, want 2", calls.Load())
	}
}

func TestModelCatalogInvalidateDropsInFlightList(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	// An early failure must not leave the old run or its caller blocked.
	t.Cleanup(unblock)
	var calls atomic.Int32
	cat := &ModelCatalog{run: func(ctx context.Context, _ string) ([]byte, error) {
		if calls.Add(1) == 1 {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return []byte("old-model  Old\n"), nil
		}
		return []byte("new-model  New\n"), nil
	}}
	done := make(chan *platforms.DirectoryCatalog, 1)
	go func() {
		got, _ := cat.DirectoryCatalog(t.Context(), "agy")
		done <- got
	}()
	<-started
	cat.Invalidate()
	// A read after Invalidate starts its own run instead of joining the old one.
	fresh, err := cat.DirectoryCatalog(t.Context(), "agy")
	if err != nil || fresh.Models.Models[0].Model != "new-model" {
		t.Fatalf("fresh = %+v, %v", fresh, err)
	}
	unblock()
	if stale := <-done; stale.Models.Models[0].Model != "old-model" {
		t.Fatalf("stale caller = %+v", stale)
	}
	again, err := cat.DirectoryCatalog(t.Context(), "agy")
	if err != nil || again.Models.Models[0].Model != "new-model" || calls.Load() != 2 {
		t.Fatalf("cached after stale run = %+v, %v, calls %d", again, err, calls.Load())
	}
}

func TestResolveModelSkipsListForPerEffortIDs(t *testing.T) {
	cat := &ModelCatalog{run: func(context.Context, string) ([]byte, error) {
		t.Error("resolving a per-effort ID listed models")
		return nil, errors.New("unexpected")
	}}
	if got, err := cat.ResolveModel(t.Context(), "agy", "antigravity/gemini-4-neon-high", ""); got != "gemini-4-neon-high" || err != nil {
		t.Fatalf("ResolveModel = %q, %v", got, err)
	}
}
