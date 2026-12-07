package inbox

import (
	"context"
	"errors"
	"testing"

	"github.com/ocman/ocman/internal/state"
)

type badgeRemotes struct {
	Remotes
	sources []string
	items   func(context.Context, string) ([]state.InboxItem, error)
}

func (r badgeRemotes) InboxSources() []string { return r.sources }
func (r badgeRemotes) InboxItems(ctx context.Context, source string) ([]state.InboxItem, error) {
	return r.items(ctx, source)
}

func TestBadgeCountOwnersAndUnavailableSources(t *testing.T) {
	for _, failingSource := range []string{"", "local", "remote"} {
		t.Run(failingSource, func(t *testing.T) {
			r := badgeRemotes{sources: []string{"local", "remote"}, items: func(_ context.Context, source string) ([]state.InboxItem, error) {
				if source == failingSource {
					return nil, errors.New("unavailable")
				}
				return []state.InboxItem{
					{ID: "same"}, {ID: "read", ReadAt: 1}, {ID: "archived", ArchivedAt: 1},
					{ID: "legacy-permission", Permission: &state.InboxPermission{}},
				}, nil
			}}
			m := NewModule(Deps{Remotes: func() Remotes { return r }})
			attention, err := m.BadgeAttention(t.Context(), map[string]bool{state.InboxGeneral: true})
			if failingSource == "local" {
				if err == nil {
					t.Fatal("local storage failure ignored")
				}
				return
			}
			if err != nil || !attention {
				t.Fatalf("badge attention = %t, %v", attention, err)
			}
		})
	}
}
