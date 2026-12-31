package grok

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/testutil"
)

func TestParseModels(t *testing.T) {
	ids := func(out string) string {
		var got []string
		for _, m := range parseModels([]byte(out)) {
			if m.Provider != ID || m.ProviderName != "Grok" || m.ModelName != m.Model || !m.IsAvailable {
				t.Errorf("model = %+v", m)
			}
			got = append(got, m.Model)
		}
		return strings.Join(got, ",")
	}
	for out, want := range map[string]string{
		// Grok 2.0.31.
		"You are logged in with grok.com.\n\nDefault model: grok-4.7\n\nAvailable models:\n  * grok-4.7 (default)\n":    "grok-4.7",
		"Available models:\n\n  * grok-4.7 (default)\n  - grok-next\n    grok-mini\n  - grok-next\n\nRun grok --help\n": "grok-4.7,grok-next,grok-mini",
		"Available models:\n  * bad\x1b[31m\n  -\n  * good\n":                                                           "good",
		"You are not logged in.\n": "",
	} {
		if got := ids(out); got != want {
			t.Errorf("parse %q = %q, want %q", out, got, want)
		}
	}
}

func TestCatalogIsCachedUntilAConnectionCheck(t *testing.T) {
	p, dir := fakeGrok(t, "signed-in"), t.TempDir()
	calls := filepath.Join(dir, "calls")
	p.CLI = filepath.Join(dir, "grok")
	script := func(body string) {
		testutil.WriteScript(t, p.CLI, "#!/bin/sh\necho \"$GROK_HOME $*\" >> '"+calls+"'\n"+body)
	}
	list := func() (*platforms.DirectoryCatalog, error) {
		return p.LiveDirectoryCatalog(t.Context(), platforms.DirectoryCatalogRequest{})
	}
	script("echo 'not signed in' >&2\nexit 1\n")
	if _, err := list(); err == nil || !strings.Contains(err.Error(), "not signed in") {
		t.Fatalf("failing list = %v", err)
	}
	script("echo 'You are not logged in.'\n")
	if got, err := list(); err != nil || got.Models.Models == nil || len(got.Models.Models) != 0 {
		t.Fatalf("empty list = %+v, %v", got, err)
	}
	script("printf 'Available models:\\n  * grok-4.7 (default)\\n'\n")
	for range 2 {
		if got, err := list(); err != nil || len(got.Models.Models) != 1 || !got.LiveConnection {
			t.Fatalf("list = %+v, %v", got, err)
		}
	}
	home, _ := p.HistoryIdentity(t.Context())
	want := home.SourceKey + " --no-auto-update models"
	lines := func() []string {
		data, err := os.ReadFile(calls)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Split(strings.TrimSpace(string(data)), "\n")
	}
	if got := lines(); len(got) != 3 || got[2] != want {
		t.Fatalf("calls = %q", got)
	}
	p.RefreshModelCatalog()
	if _, err := list(); err != nil || len(lines()) != 4 {
		t.Fatalf("connection check kept the old list: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	p.catalog.sem <- struct{}{}
	defer func() { <-p.catalog.sem }()
	if _, err := p.catalog.DirectoryCatalog(ctx, p.CLI); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled list = %v", err)
	}
}

func TestResolveModelNeverNeedsTheList(t *testing.T) {
	c := agent().Catalog
	for ref, want := range map[string]string{"": "", "grok/grok-4.7": "grok-4.7", "grok-next": "grok-next"} {
		if got, err := c.ResolveModel(t.Context(), "/missing", ref, ""); err != nil || got != want {
			t.Errorf("resolve %q = %q, %v", ref, got, err)
		}
	}
	if _, err := c.ResolveModel(t.Context(), "/missing", "grok-4.7", "high"); !errors.Is(err, platforms.ErrUnsupported) {
		t.Errorf("reasoning level = %v, want unsupported", err)
	}
}
