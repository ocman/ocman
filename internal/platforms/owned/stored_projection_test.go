package owned

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/sessioncompaction"
	"github.com/ocman/ocman/internal/sessionplan"
	"github.com/ocman/ocman/internal/sessionusage"
)

type storedProjector struct {
	*nativePlatform
	t        *testing.T
	observed bool
}

func (p *storedProjector) EnrichStoredSessions(_ context.Context, rows []db.Session, parents map[string]string) error {
	for i := range rows {
		if rows[i].ID != "native" || rows[i].Directory != "/stored" {
			p.t.Fatalf("incorrect source-local overlay metadata: %+v", rows[i])
		}
		rows[i].Status = db.StatusWaiting
		rows[i].PendingPermission = true
		rows[i].Title = "must not overwrite stored title"
		rows[i].TotalCost = 100
	}
	p.observed = true
	return nil
}
func (p *storedProjector) ChangesFromStored(_ context.Context, detail *platforms.SessionDetail) (*platforms.SessionChanges, error) {
	if detail.Session.ID != "native" || len(detail.Messages) != 2 || detail.Parts[0].ID != "part" {
		p.t.Fatal("projector did not receive ingested content")
	}
	return &platforms.SessionChanges{SessionID: "native", Supported: true, FilesChanged: 1}, nil
}
func (p *storedProjector) InfoFromStored(_ context.Context, detail *platforms.SessionDetail) (*platforms.SessionInfo, error) {
	return &platforms.SessionInfo{SessionID: detail.Session.ID, Tokens: platforms.TokenTotals{Input: 7}}, nil
}
func (p *storedProjector) DirectoryCatalogFromStored(_ context.Context, req platforms.DirectoryCatalogRequest, recents []db.RecentModel, defaults db.SessionDefaults, _ bool) (*platforms.DirectoryCatalog, error) {
	if req.Directory != "/stored" || len(recents) != 1 || recents[0].Provider != "p" || recents[0].Model != "model" {
		p.t.Fatalf("catalogue used native history: %+v %v", req, recents)
	}
	return &platforms.DirectoryCatalog{DefaultModel: defaults.Model, Models: &platforms.SessionModelsResponse{}, Agents: []platforms.AgentCatalogEntry{{Name: "agent"}}, Commands: []platforms.SlashCommandEntry{{Name: "command"}}}, nil
}

func TestPlatformProjectionReceivesStoredFactsAndCanOnlyOverlayLiveFields(t *testing.T) {
	a, p, id := storedFixture(t)
	source := &storedProjector{nativePlatform: p, t: t}
	a.native = source
	row, err := a.SessionSummary(t.Context(), id)
	if err != nil || !source.observed || row.Title != "stored" || row.TotalCost != 0.5 || !row.PendingPermission || row.Status != db.StatusWaiting {
		t.Fatalf("overlay replaced persisted facts: %+v %v", row, err)
	}
	if changes, err := a.SessionChanges(t.Context(), id); err != nil || changes.SessionID != id || changes.FilesChanged != 1 {
		t.Fatalf("changes: %+v %v", changes, err)
	}
	if info, err := a.SessionInfo(t.Context(), id); err != nil || info.SessionID != id || info.Tokens.Input != 7 {
		t.Fatalf("info: %+v %v", info, err)
	}
	if catalog, err := a.DirectoryCatalog(t.Context(), platforms.DirectoryCatalogRequest{Directory: "/stored"}); err != nil || catalog.DefaultModel != "p/model" {
		t.Fatalf("catalogue: %+v %v", catalog, err)
	}
	if agents, err := a.AgentCatalog(t.Context(), id); err != nil || len(agents) != 1 {
		t.Fatalf("agents: %v %v", agents, err)
	}
	if commands, err := a.SlashCommands(t.Context(), id); err != nil || len(commands) != 1 {
		t.Fatalf("commands: %v %v", commands, err)
	}
	if models, err := a.SessionModels(t.Context(), id); err != nil || models == nil {
		t.Fatalf("models: %+v %v", models, err)
	}
}

func TestSessionInfoReadsReportedUsageWithoutReplacingAccounting(t *testing.T) {
	a, p, id := storedFixture(t)
	a.native = &storedProjector{nativePlatform: p, t: t}
	u := sessionusage.ReportedUsage{Used: 0, Size: 100, ObservedAt: 1, Cost: &sessionusage.ReportedCost{Amount: 0, Currency: "credits"}}
	if err := a.recordReportedUsage(t.Context(), "native", u); err != nil {
		t.Fatal(err)
	}
	info, err := a.SessionInfo(t.Context(), id)
	if err != nil || info == nil || info.Context.Limit != 100 || info.Tokens.Input != 7 || info.ReportedCost == nil || *info.ReportedCost != *u.Cost {
		t.Fatalf("session info = %+v, %v", info, err)
	}
	detail, err := a.Session(t.Context(), id, 1, 0)
	if err != nil || detail.ReportedUsage == nil || detail.ReportedUsage.Used != 0 || detail.ReportedUsage.Size != 100 || detail.ReportedUsage.Cost == nil || *detail.ReportedUsage.Cost != *u.Cost || len(detail.Messages) != 1 {
		t.Fatalf("latest page reported usage = %+v, %v", detail, err)
	}
	older, err := a.Session(t.Context(), id, 1, 1)
	if err != nil || older.ReportedUsage != nil || len(older.Messages) != 1 {
		t.Fatalf("older page = %+v, %v", older, err)
	}
	row, err := a.SessionSummary(t.Context(), id)
	if err != nil || row == nil || row.TotalCost != 0.5 {
		t.Fatalf("message accounting changed: %+v, %v", row, err)
	}
}

func TestStoredACPObservationsWithoutLiveSessionInfo(t *testing.T) {
	a, _, id := storedFixture(t)
	ctx := t.Context()
	var notified []string
	a.lifecycle.sink.OnSessionPlanChanged = func(_ string, id string) { notified = append(notified, id) }
	plan := sessionplan.Change{Plan: sessionplan.Plan{ID: "current", Kind: "markdown", Markdown: "# Next"}, ObservedAt: 1}
	for _, native := range []string{"native", "native", "unbound"} {
		if err := a.recordSessionPlan(ctx, native, plan); err != nil {
			t.Fatal(err)
		}
	}
	// An unknown native session is adopted, so its plan is addressed by its
	// own Ocman ID like every other observation.
	if len(notified) != 2 || notified[0] != id || notified[1] == id || !sessioncatalog.IsID(notified[1]) {
		t.Fatalf("expected notifications addressed to %q and the adopted session, got %v", id, notified)
	}
	info, err := a.addSessionObservations(ctx, id, nil, platforms.ErrUnsupported)
	if err != nil || info == nil || info.SessionID != id || len(info.Plans) != 1 || info.Plans[0].Markdown != plan.Plan.Markdown {
		t.Fatalf("expected stored plan without live diagnostics: %+v, %v", info, err)
	}
	patch := sessioncompaction.Patch{ID: "compact", Status: "completed", ObservedAt: 1, Summary: json.RawMessage(`[{"type":"text","text":"retained"}]`)}
	if err := a.recordCompaction(ctx, "native", patch); err != nil {
		t.Fatal(err)
	}
	detail, err := a.storedConversation(ctx, id, 1, 1)
	if err != nil || detail == nil || len(detail.Compactions) != 1 || detail.Compactions[0].ID != patch.ID || len(detail.Messages) != 1 {
		t.Fatalf("expected compaction separate from the paged message: %+v, %v", detail, err)
	}
}
