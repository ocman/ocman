package sessionhandoff

import (
	"context"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/platformtest"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
)

type accountingPlatform struct {
	*platformtest.Fake
}

func (accountingPlatform) StoredSessionSummary(_ context.Context, id string) (*db.Session, error) {
	return &db.Session{ID: id, TotalCost: 2, TotalEstCost: 3, TotalEffectiveCost: 4}, nil
}

func TestMergeCostAcrossResumedBindings(t *testing.T) {
	ctx := t.Context()
	store, err := state.Open(statetest.Path(t), Schema)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	first := Segment{Root: "root", Binding: "root", Platform: "first"}
	second := Segment{Binding: "second", Platform: "second"}
	other := accountingPlatform{&platformtest.Fake{PlatformID: "second", SessionFn: func(id string) (*platforms.SessionDetail, error) {
		t.Fatalf("cost read loaded conversation %s", id)
		return nil, nil
	}}}
	m := &Module{Deps: Deps{Store: store, Lookup: func(id platforms.ID) (platforms.Platform, bool) {
		return other, id == "second"
	}}}
	active := first
	for _, target := range []Segment{second, first, second, first} {
		if err := m.commit(ctx, active, target, active.Start+1); err != nil {
			t.Fatal(err)
		}
		active, err = m.Active(ctx, first.Root)
		if err != nil {
			t.Fatal(err)
		}
	}
	row := db.Session{ID: first.Binding, TotalCost: 5, TotalEstCost: 6, TotalEffectiveCost: 7}
	d := &platforms.SessionDetail{Session: &row, SessionTree: []db.Session{row}, TotalMessages: active.Start + 1}
	if err := m.Merge(ctx, active, d, 0, 0, -1); err != nil {
		t.Fatal(err)
	}
	for _, got := range []db.Session{*d.Session, d.SessionTree[0]} {
		if got.TotalCost != 7 || got.TotalEstCost != 9 || got.TotalEffectiveCost != 11 {
			t.Fatalf("costs = %v / %v / %v, want 7 / 9 / 11", got.TotalCost, got.TotalEstCost, got.TotalEffectiveCost)
		}
	}
}
