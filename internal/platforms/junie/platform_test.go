package junie

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/testutil"
)

// stream collects the events of an open conversation.
type stream struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *stream) Write(b []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(b)
}

func (s *stream) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

// bindSession records managedID as started by Ocman.
func bindSession(t *testing.T, p *Platform, binding string) {
	t.Helper()
	dir := filepath.Join(p.StateDir, fmt.Sprintf("managed-%x", sha256.Sum256([]byte(p.Root))))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, managedID+".json"), []byte(binding), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestUsesTheJunieHomeOfTheCLI(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("JUNIE_HOME", "")
	if got := DefaultHome(); got != filepath.Join(home, ".junie") {
		t.Fatalf("default home = %q", got)
	}
	t.Setenv("JUNIE_HOME", "/elsewhere")
	if got := DefaultHome(); got != "/elsewhere" {
		t.Fatalf("JUNIE_HOME ignored: %q", got)
	}
	cfg := testConfig(t)
	missing := filepath.Join(home, "missing")
	for name, broken := range map[string]Config{
		"relative home": {Root: "relative", DataDir: cfg.DataDir, State: cfg.State},
		"no data dir":   {Root: cfg.Root, State: cfg.State},
		"no state":      {Root: cfg.Root, DataDir: cfg.DataDir},
		"missing home":  {Root: missing, DataDir: cfg.DataDir, State: cfg.State},
	} {
		if _, err := NewManaged(t.Context(), broken); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	if _, err := os.Lstat(missing); !os.IsNotExist(err) {
		t.Errorf("created the Junie home: %v", err)
	}
	real := t.TempDir()
	cfg.Root = filepath.Join(home, "link")
	if err := os.Symlink(real, cfg.Root); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	p, err := NewManaged(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	// The source key keeps the configured path, so imported history keeps its
	// identity; bindings follow the directory itself.
	if id, err := p.HistoryIdentity(t.Context()); err != nil || id.SourceKey != cfg.Root || id.Name != "Junie" || p.Available(t.Context()) {
		t.Fatalf("identity = %+v, %v", id, err)
	}
	if resolved, err := filepath.EvalSymlinks(real); err != nil || p.Root != resolved {
		t.Fatalf("root = %q, want %q", p.Root, resolved)
	}
}

// A changed JUNIE_HOME must not redirect a saved connection.
func TestReadsTheSavedJunieHome(t *testing.T) {
	cfg := testConfig(t)
	addSession(t, cfg.Root, managedID, "/work")
	t.Setenv("JUNIE_HOME", t.TempDir())
	t.Setenv("PATH", filepath.Dir(fakeCLI(t)))
	p, err := NewManaged(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if entries, err := p.HistoryInventory(t.Context()); err != nil || len(entries) != 1 {
		t.Fatalf("inventory = %+v, %v", entries, err)
	}
}

func TestAddsOcmansSkillsToTheJunieHome(t *testing.T) {
	cfg := testConfig(t)
	cfg.Skills = map[string][]byte{"ocman-sessions": []byte("catalog")}
	own := filepath.Join(cfg.Root, "skills", "mine", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(own), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(own, []byte("my skill"), 0o600); err != nil {
		t.Fatal(err)
	}
	fakeJunie(t, cfg)
	if got, err := os.ReadFile(filepath.Join(cfg.Root, "skills", "ocman-sessions", "SKILL.md")); err != nil || !strings.HasPrefix(string(got), "catalog") {
		t.Errorf("catalog skill = %q, %v", got, err)
	}
	if got, err := os.ReadFile(own); err != nil || string(got) != "my skill" {
		t.Errorf("the user's skill = %q, %v", got, err)
	}

	cfg = testConfig(t)
	cfg.Skills = map[string][]byte{"ocman-sessions": []byte("catalog")}
	if err := os.WriteFile(filepath.Join(cfg.Root, "skills"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := fakeJunie(t, cfg).HistoryInventory(t.Context()); err != nil {
		t.Fatalf("skills that cannot be installed disable Junie: %v", err)
	}
}

func TestSessionsStartedByOcmanAreWritableBeforeJunieListsThem(t *testing.T) {
	p, ctx := fakeJunie(t, testConfig(t)), t.Context()
	if p.ID() != ID || p.DisplayName() != "Junie" || !p.Available(ctx) {
		t.Fatal("unexpected platform description")
	}
	if caps := p.Capabilities(); !caps.Composer || !caps.AutoApprove || !caps.ModelCatalog {
		t.Fatalf("capabilities = %+v", caps)
	}
	bindSession(t, p, `{"directory":"/work","created":7}`)
	if row, err := p.SessionIdentityMetadata(ctx, managedID); err != nil || row.Directory != "/work" || row.TimeCreated != 7 {
		t.Fatalf("metadata = %+v, %v", row, err)
	}
	if life, err := p.SessionLifecycle(ctx, managedID); err != nil || life.ReadOnly || life.Status != db.StatusDone {
		t.Fatalf("lifecycle = %+v, %v", life, err)
	}
	if err := p.HistoryCommitted(ctx, managedID, &db.HistorySnapshot{}); err != nil {
		t.Fatal(err)
	}
}

// Junie has no switch that removes every tool. Read .agents/platforms.md before
// adding a helper here.
func TestToolFreeHelperIsNotOffered(t *testing.T) {
	if _, ok := any((*Platform)(nil)).(platforms.ToolFreeHelper); ok {
		t.Fatal("this platform can't guarantee a helper without tools")
	}
}

func TestInspectionRequiresTheCLIAndTmux(t *testing.T) {
	previous := runVersion
	t.Cleanup(func() { runVersion = previous })
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if got, err := InspectConfiguration(t.Context()); err != nil || got.Ready || !strings.Contains(got.Prerequisites[0].Detail, "not found") {
		t.Fatalf("missing CLI = %+v, %v", got, err)
	}
	testutil.WriteScript(t, filepath.Join(dir, "junie"), "#!/bin/sh\necho 'log: /tmp/x.log' >&2\necho 'Junie version: 99.1.2 (4327.12)'\n")
	if got, err := InspectConfiguration(t.Context()); err != nil || got.Ready || !got.Prerequisites[0].OK || !strings.Contains(got.Prerequisites[1].Detail, "Install tmux") {
		t.Fatalf("missing tmux = %+v, %v", got, err)
	}
	testutil.WriteScript(t, filepath.Join(dir, "tmux"), "#!/bin/sh\nexit 0\n")
	if got, err := InspectConfiguration(t.Context()); err != nil || !got.Ready || got.NativeVersion != "99.1.2" {
		t.Fatalf("installed CLI = %+v, %v", got, err)
	}
	p := fakeJunie(t, testConfig(t))
	t.Setenv("JUNIE_HOME", "/stale")
	runVersion = func(_ context.Context, _ string, env []string) ([]byte, error) {
		if !slices.Contains(env, "JUNIE_HOME="+p.Root) || slices.Contains(env, "JUNIE_HOME=/stale") {
			t.Error("checked the version in another home")
		}
		return []byte("Junie version: 1.2"), nil
	}
	if got, err := p.InspectConnection(t.Context()); err != nil || got.NativeVersion != "1.2" {
		t.Fatalf("connection = %+v, %v", got, err)
	}
	for _, output := range []string{"cursor 1.0", "Junie version: "} {
		runVersion = func(context.Context, string, []string) ([]byte, error) { return []byte(output), nil }
		if got, err := p.InspectConnection(t.Context()); err != nil || got.Ready {
			t.Fatalf("%q = %+v, %v", output, got, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := p.InspectConnection(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled inspection = %v", err)
	}
}
