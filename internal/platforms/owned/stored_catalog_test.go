package owned

import (
	"context"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

// Platforms without providers record bare model IDs; the remembered default
// must mark the recent row instead of adding a duplicate.
func TestHistoricalCatalogListsUnqualifiedDefaultOnce(t *testing.T) {
	for _, tc := range []struct{ provider, model, def string }{
		{"", "gemini-4-hydrogen-high", "gemini-4-hydrogen-high"},
		{"anthropic", "claude-opus-5-5", "anthropic/claude-opus-5-5"},
	} {
		catalog := historicalCatalog([]db.RecentModel{{Provider: tc.provider, Model: tc.model}}, db.SessionDefaults{Model: tc.def})
		models := catalog.Models.Models
		if len(models) != 1 || !models[0].IsSessionDefault || models[0].RecentRank != 1 {
			t.Fatalf("%s: want one recent session-default row, got %+v", tc.def, models)
		}
	}
}

// catalogRequests records what the platform was asked for.
type catalogRequests struct {
	*nativePlatform
	last platforms.DirectoryCatalogRequest
}

func (p *catalogRequests) DirectoryCatalogFromStored(_ context.Context, req platforms.DirectoryCatalogRequest, _ []db.RecentModel, _ db.SessionDefaults, _ bool) (*platforms.DirectoryCatalog, error) {
	p.last = req
	return &platforms.DirectoryCatalog{Models: &platforms.SessionModelsResponse{}}, nil
}

// Agents and commands are slow to read, and a model list does not need them.
func TestSessionModelsAsksForModelsOnly(t *testing.T) {
	a, p, id := storedFixture(t)
	source := &catalogRequests{nativePlatform: p}
	a.native = source
	if _, err := a.SessionModels(t.Context(), id); err != nil || !source.last.ModelsOnly || source.last.Directory != "/stored" {
		t.Fatalf("models request = %+v, %v", source.last, err)
	}
	if _, err := a.AgentCatalog(t.Context(), id); err != nil || source.last.ModelsOnly {
		t.Fatalf("agents request = %+v, %v", source.last, err)
	}
}
