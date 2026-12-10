package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/ocman/ocman/internal/convstream"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/owned"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/state/statetest"
	"github.com/ocman/ocman/internal/statev2/statev2test"
)

type canonicalMetadataNative struct{ *fakePlatform }

func (*canonicalMetadataNative) HistoryIdentity(context.Context) (platforms.HistoryIdentity, error) {
	return platforms.HistoryIdentity{Platform: "opencode", SourceKey: "source"}, nil
}
func (p *canonicalMetadataNative) HistoryInventory(context.Context) ([]db.HistoryEntry, error) {
	out := make([]db.HistoryEntry, len(p.SessionList))
	for i, row := range p.SessionList {
		out[i] = db.HistoryEntry{ID: row.ID, Version: "v1"}
	}
	return out, nil
}
func (p *canonicalMetadataNative) HistorySnapshot(_ context.Context, id string) (*db.HistorySnapshot, error) {
	for _, row := range p.SessionList {
		if row.ID == id {
			return &db.HistorySnapshot{Session: row, Version: "v1", Messages: []db.Message{}, Parts: []db.Part{}}, nil
		}
	}
	return nil, platforms.ErrNotFound
}
func (p *canonicalMetadataNative) SessionIdentityMetadata(ctx context.Context, id string) (*db.Session, error) {
	snapshot, err := p.HistorySnapshot(ctx, id)
	if err != nil {
		return nil, err
	}
	return &snapshot.Session, nil
}

func TestArtifactListColdSessionOwnership(t *testing.T) {
	catalogDB := statetest.Open(t, sessioncatalog.Schema)
	catalogue, err := sessioncatalog.New(catalogDB)
	if err != nil {
		t.Fatal(err)
	}
	source := sessioncatalog.Source{OwnerID: "owner", Platform: "opencode", SourceKey: "source"}
	if _, err := catalogue.Reconcile(t.Context(), source, []sessioncatalog.NativeSession{{ID: "root", Directory: "/repo"}}); err != nil {
		t.Fatal(err)
	}
	row, err := catalogue.FindBinding(t.Context(), sessioncatalog.Binding{OwnerID: source.OwnerID, Platform: source.Platform, SourceKey: source.SourceKey, NativeID: "root"})
	if err != nil {
		t.Fatal(err)
	}
	native := &canonicalMetadataNative{fakePlatform: &fakePlatform{PlatformID: "opencode"}}
	adapter, err := owned.New(t.Context(), native, catalogue, statev2test.Open(t), "owner")
	if err != nil {
		t.Fatal(err)
	}
	registry := platforms.NewRegistry()
	registry.Register(adapter)
	if err := registry.EnableCanonicalSessions(); err != nil {
		t.Fatal(err)
	}
	s := New(nil, statetest.Open(t, ModuleSchemas()...), "127.0.0.1:0", registry, nil)
	list := func(id string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/artifacts?platform=opencode&includeDescendants=1&sessionId="+id, nil)
		rec := httptest.NewRecorder()
		serveModule(s, s.artifactsModule(), rec, req)
		return rec
	}
	if rec := list("ocm_00000000-0000-4000-8000-000000000001"); rec.Code != http.StatusOK {
		t.Fatalf("list for missing session = %d %s, want 200", rec.Code, rec.Body)
	}
	// Close only the owner catalogue, leaving the artifact store available.
	// The existing row hasn't been routed yet, so the first request must probe it.
	if err := catalogDB.Close(); err != nil {
		t.Fatal(err)
	}
	if rec := list(row.ID); rec.Code != http.StatusInternalServerError {
		t.Fatalf("list with unavailable catalogue = %d %s, want 500", rec.Code, rec.Body)
	}
}

// Parent, directory and descendant lookups read the ingested read model
// through the canonical adapter, never the native database or a transcript.
func TestCanonicalMetadataUsesIngestedReadModel(t *testing.T) {
	core := statetest.Open(t, ModuleSchemas()...)
	catalogue, err := sessioncatalog.New(core)
	if err != nil {
		t.Fatal(err)
	}
	transcriptReads := 0
	native := &canonicalMetadataNative{fakePlatform: &fakePlatform{PlatformID: "opencode", SessionList: []db.Session{{ID: "root", Directory: "/repo", Title: "root title"}, {ID: "child", ParentID: "root", Directory: "/repo/sub", Title: "child title"}}}}
	native.SessionFn = func(string) (*platforms.SessionDetail, error) {
		transcriptReads++
		return nil, platforms.ErrNotFound
	}
	history := statev2test.Open(t)
	adapter, err := owned.New(t.Context(), native, catalogue, history, "owner")
	if err != nil {
		t.Fatal(err)
	}
	registry := platforms.NewRegistry()
	registry.Register(adapter)
	if err := registry.EnableCanonicalSessions(); err != nil {
		t.Fatal(err)
	}
	s := New(nil, core, "127.0.0.1:0", registry, nil).WithConversationHistory(history, "owner")
	ingestHistory(t, s, history, 2)
	root, err := catalogue.FindBinding(t.Context(), sessioncatalog.Binding{OwnerID: "owner", Platform: "opencode", SourceKey: "source", NativeID: "root"})
	if err != nil {
		t.Fatal(err)
	}
	child, err := catalogue.FindBinding(t.Context(), sessioncatalog.Binding{OwnerID: "owner", Platform: "opencode", SourceKey: "source", NativeID: "child"})
	if err != nil {
		t.Fatal(err)
	}
	if parent, ok := s.autoapproveEngineDeps().ParentSessionID(t.Context(), child.ID); !ok || parent != root.ID {
		t.Errorf("parent lookup bypassed canonical adapter: %q %v", parent, ok)
	}
	if directory, err := s.autoApproveSessionDir(child.ID); err != nil || directory != "/repo/sub" {
		t.Errorf("directory lookup failed: %q %v", directory, err)
	}
	if !s.isDescendantSession(t.Context(), convstream.Key{Platform: "opencode", SessionID: root.ID}, child.ID) {
		t.Error("descendant lookup bypassed canonical adapter")
	}
	if ids, err := s.sessionDescendants(t.Context(), root.ID); err != nil || !slices.Equal(ids, []string{root.ID, child.ID}) {
		t.Errorf("artifact descendant lookup = %v, %v; want root and child", ids, err)
	}
	if transcriptReads != 0 {
		t.Errorf("metadata lookup read transcript %d times", transcriptReads)
	}
}
