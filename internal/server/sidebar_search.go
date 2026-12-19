package server

import (
	"context"
	"slices"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

func (s *Server) sidebarSearchWithoutPlugins(ctx context.Context, q platforms.SidebarQuery) ([]db.Session, error) {
	pluginIDs, err := s.handoffModule().PluginConversationIDs(ctx)
	if err != nil {
		return nil, err
	}
	page := q
	page.Offset, page.Sticky = 0, false
	if page.Limit > 0 {
		page.Limit += q.Offset
	}
	// Widen the sorted prefix only when excluded rows leave the page short.
	// Filtering after public ID projection also works with older remote owners.
	for {
		rows, err := s.sidebarSessionRows(ctx, page, false)
		if err != nil {
			return nil, err
		}
		exhausted := page.Limit == 0 || len(rows) < page.Limit
		rows = slices.DeleteFunc(rows, func(row db.Session) bool {
			return row.Origin == "plugin" || pluginIDs[row.ID]
		})
		if exhausted || len(rows) >= q.Offset+q.Limit {
			rows = rows[min(q.Offset, len(rows)):]
			if q.Limit > 0 && len(rows) > q.Limit {
				rows = rows[:q.Limit]
			}
			return rows, nil
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		page.Limit *= 2
	}
}
