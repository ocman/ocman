package owned

import (
	"testing"

	"github.com/ocman/ocman/internal/db"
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
