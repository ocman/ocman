package owned

import (
	"context"
	"errors"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessioncatalog"
)

type recentPlatform struct {
	*nativePlatform
	complete bool
	err      error
}

func (p *recentPlatform) HistoryRecentInventory(context.Context) ([]db.HistoryEntry, bool, error) {
	return []db.HistoryEntry{{ID: "native", Version: "v1"}}, p.complete, p.err
}

func TestHistoryRecentInventoryUsesCanonicalIdentities(t *testing.T) {
	a, p, _ := fixture(t)
	if _, _, err := a.HistoryRecentInventory(t.Context()); !errors.Is(err, platforms.ErrUnsupported) {
		t.Fatalf("unsupported recent inventory: %v", err)
	}
	native := &recentPlatform{nativePlatform: p, complete: true}
	a.native = native
	rows, complete, err := a.HistoryRecentInventory(t.Context())
	if err != nil || !complete || len(rows) != 1 || !sessioncatalog.IsID(rows[0].ID) || rows[0].Version != "v1" {
		t.Fatalf("recent inventory = %+v %v %v", rows, complete, err)
	}
	native.complete = false
	if _, complete, err = a.HistoryRecentInventory(t.Context()); err != nil || complete {
		t.Fatalf("partial inventory looked complete: %v %v", complete, err)
	}
	native.err = errors.New("offline")
	if _, _, err = a.HistoryRecentInventory(t.Context()); !errors.Is(err, native.err) {
		t.Fatalf("failure hidden: %v", err)
	}
	p.source = "another-source"
	if _, _, err = a.HistoryRecentInventory(t.Context()); err == nil {
		t.Fatal("changed source accepted")
	}
}
