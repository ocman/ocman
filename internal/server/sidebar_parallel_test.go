package server

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

type parallelSidebarLocal struct {
	*compactTestPlatform
	read func(context.Context) ([]db.Session, error)
}

func (p *parallelSidebarLocal) SidebarSessionsFor(ctx context.Context, _ []platforms.SidebarSource, _ platforms.SidebarQuery) ([]db.Session, error) {
	return p.read(ctx)
}

type parallelSidebarRemote struct {
	*remoteCompactTestPlatform
	read func(context.Context) ([]db.Session, error)
}

func (p *parallelSidebarRemote) SidebarSessions(ctx context.Context, _ platforms.SidebarQuery) ([]db.Session, error) {
	return p.read(ctx)
}

func TestSidebarCancelsAndJoinsRemoteOnLocalFailure(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	started, stopped := make(chan struct{}), make(chan struct{})
	localErr := errors.New("local read failed")
	reg.Register(&parallelSidebarLocal{
		compactTestPlatform: &compactTestPlatform{fakePlatform: &fakePlatform{PlatformID: "local"}},
		read: func(ctx context.Context) ([]db.Session, error) {
			select {
			case <-started:
				return nil, localErr
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
	})
	reg.Register(&parallelSidebarRemote{
		remoteCompactTestPlatform: &remoteCompactTestPlatform{fakePlatform: &fakePlatform{PlatformID: "r-box:test"}},
		read: func(ctx context.Context) ([]db.Session, error) {
			close(started)
			<-ctx.Done()
			close(stopped)
			return nil, ctx.Err()
		},
	})
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if _, err := s.sidebarSessionRows(ctx, platforms.SidebarQuery{}, false); !errors.Is(err, localErr) {
		t.Fatalf("error = %v, want local failure", err)
	}
	select {
	case <-stopped:
	default:
		t.Fatal("returned before remote worker stopped")
	}
}
