package junie

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/platforms"
)

func TestCatalogListsTheModelsOfANewSession(t *testing.T) {
	cfg := testConfig(t)
	p := fakeJunie(t, cfg)
	list := func() (*platforms.DirectoryCatalog, error) {
		return p.LiveDirectoryCatalog(t.Context(), platforms.DirectoryCatalogRequest{})
	}
	signedOut := filepath.Join(cfg.Root, "signed-out")
	if err := os.WriteFile(signedOut, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := list(); !errors.Is(err, errSignedOut) {
		t.Fatalf("signed out = %v", err)
	}
	if err := os.Remove(signedOut); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		got, err := list()
		if err != nil || !got.LiveConnection || len(got.Models.Models) != 2 {
			t.Fatalf("list = %+v, %v", got, err)
		}
		pro, mini := got.Models.Models[0], got.Models.Models[1]
		if pro.Provider != ID || pro.Model != "v1:6:custom:custom:pro" || pro.ModelName != "Pro" || pro.Description != "Custom" ||
			!pro.IsAvailable || !slices.Equal(pro.Reasoning, []string{"low", "high"}) {
			t.Fatalf("model = %+v", pro)
		}
		if mini.Model != "v1:6:custom:custom:team/mini" || len(mini.Reasoning) != 0 {
			t.Fatalf("model = %+v", mini)
		}
	}
	if got := lines(t, cfg.Root, "created"); len(got) != 1 {
		t.Fatalf("cached list started %d sessions", len(got))
	}
	p.RefreshModelCatalog()
	if _, err := list(); err != nil || len(lines(t, cfg.Root, "created")) != 2 {
		t.Fatalf("connection check kept the old list: %v", err)
	}
	// The sessions used for listing are gone.
	if left, err := os.ReadDir(filepath.Join(cfg.Root, "sessions")); err != nil || len(left) != 0 {
		t.Fatalf("left sessions %v, %v", left, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	p.catalog.sem <- struct{}{}
	defer func() { <-p.catalog.sem }()
	if _, err := p.catalog.DirectoryCatalog(ctx, p.CLI); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled list = %v", err)
	}
}

// An empty list must not be cached, because the models can still appear.
func TestCatalogRetriesAfterAnEmptyList(t *testing.T) {
	cfg := testConfig(t)
	p := fakeJunie(t, cfg)
	flag := filepath.Join(cfg.Root, "no-models")
	if err := os.WriteFile(flag, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := p.catalog.DirectoryCatalog(t.Context(), p.CLI); err != nil || len(got.Models.Models) != 0 {
		t.Fatalf("list without models = %+v, %v", got, err)
	}
	if err := os.Remove(flag); err != nil {
		t.Fatal(err)
	}
	if got, err := p.catalog.DirectoryCatalog(t.Context(), p.CLI); err != nil || len(got.Models.Models) != 2 {
		t.Fatalf("list = %+v, %v", got, err)
	}
}

// A cancelled listing deletes its session too, and caches no partial list.
func TestCancelledListDeletesItsSession(t *testing.T) {
	cfg := testConfig(t)
	p := fakeJunie(t, cfg)
	settle := modelSettle
	modelSettle = time.Minute // only the cancellation can end the listing
	defer func() { modelSettle = settle }()
	partial := filepath.Join(cfg.Root, "first-models-only")
	if err := os.WriteFile(partial, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	listed := make(chan error, 1)
	go func() {
		defer close(listed)
		_, err := p.catalog.DirectoryCatalog(ctx, p.CLI)
		listed <- err
	}()
	defer func() {
		cancel()
		for range listed { // wait for the listing on every exit
		}
	}()
	eventually(t, "the client to receive the first models", func() bool {
		_, err := os.Stat(filepath.Join(cfg.Root, "received"))
		return err == nil
	})
	cancel()
	if err := <-listed; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled list = %v", err)
	}
	modelSettle = settle
	if err := os.Remove(partial); err != nil {
		t.Fatal(err)
	}
	if left, err := os.ReadDir(filepath.Join(cfg.Root, "sessions")); err != nil || len(left) != 0 {
		t.Fatalf("left sessions %v, %v", left, err)
	}
	if got, err := p.catalog.DirectoryCatalog(t.Context(), p.CLI); err != nil || len(got.Models.Models) != 2 {
		t.Fatalf("list = %+v, %v", got, err)
	}
}

func TestCatalogReportsACLIThatCannotStart(t *testing.T) {
	c := newModelCatalog(t.TempDir(), filepath.Join(t.TempDir(), "models"), "")
	if _, err := c.DirectoryCatalog(t.Context(), "/missing"); err == nil {
		t.Fatal("listed the models of a missing CLI")
	}
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := newModelCatalog("", filepath.Join(file, "models"), "").DirectoryCatalog(t.Context(), "/missing"); err == nil {
		t.Fatal("listed models without a directory")
	}
}

func TestResolveModelNeverNeedsTheList(t *testing.T) {
	c := agent().Catalog
	for _, tc := range []struct{ model, level, want string }{
		{"", "", ""},
		{"junie/v1:custom:pro", "", "junie/v1:custom:pro"},
		{"junie/v1:team/mini", "high", "junie/v1:team/mini@effort=high"},
		{"v1:team/mini", "", "junie/v1:team/mini"}, // without the prefix, as the supervisor gets it
		{"junie/v1:pro@effort=low", "", "junie/v1:pro@effort=low"},
		{"junie/v1:pro@effort=low", "high", "junie/v1:pro@effort=high"},
		{"", "low", "junie/@effort=low"},
	} {
		if got, err := c.ResolveModel(t.Context(), "/missing", tc.model, tc.level); err != nil || got != tc.want {
			t.Errorf("resolve %q, %q = %q, %v; want %q", tc.model, tc.level, got, err, tc.want)
		}
	}
	if _, err := c.ResolveModel(t.Context(), "/missing", "junie/pro", "a@b"); !errors.Is(err, platforms.ErrUnsupported) {
		t.Errorf("malformed level = %v", err)
	}
}
