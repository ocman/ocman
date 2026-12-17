package owned

import (
	"testing"

	"github.com/ocman/ocman/internal/sessioncatalog"
)

// Ocman-to-native resolution always asks the catalogue. Native-to-Ocman
// bindings may be cached, but a remembered native target would keep routing
// an Ocman ID to a session the catalogue no longer binds.
func TestOcmanIDsResolveNativeSessionsFromCatalogueEveryTime(t *testing.T) {
	a, _, store := fixture(t)
	row, err := a.canonical(t.Context(), "native")
	if err != nil {
		t.Fatal(err)
	}
	if a.LiveStatus(row.ID) == nil {
		t.Fatal("bound session has no live state")
	}
	if err := store.Scrub(t.Context(), sessioncatalog.Source{OwnerID: "owner", Platform: "test", SourceKey: "source"}, "native"); err != nil {
		t.Fatal(err)
	}
	if live := a.LiveStatus(row.ID); live != nil {
		t.Fatalf("purged Ocman ID still resolved to its native session: %+v", live)
	}
}
