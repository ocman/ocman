package idleprojects

import (
	"context"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

type inventoryPlatform struct {
	*fakePlatform
	reads int
	id    platforms.ID
}

func (p *inventoryPlatform) ID() platforms.ID {
	if p.id != "" {
		return p.id
	}
	return p.fakePlatform.ID()
}

func (p *inventoryPlatform) SidebarSessions(ctx context.Context, q platforms.SidebarQuery) ([]db.Session, error) {
	p.reads++
	return p.fakePlatform.SidebarSessions(ctx, q)
}

type inventoryRuntime struct {
	*fakeRuntime
	resolutions map[string]int
}

func (r *inventoryRuntime) ProjectRoot(ctx context.Context, directory string) (string, error) {
	r.resolutions[directory]++
	return r.fakeRuntime.ProjectRoot(ctx, directory)
}
