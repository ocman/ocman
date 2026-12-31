package server

import (
	"context"
	"errors"
	"fmt"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platformconnections"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/worktreecleanup"
)

func (s *Server) worktreeCleanupModule() *worktreecleanup.Module {
	return worktreecleanup.New(worktreecleanup.Deps{
		Store:   s.stateDB,
		Entries: s.registry.Entries,
		Router:  s.router,
		Stored:  s.storedCleanupSessions(),
		Native:  &s.cleanupNative,
		Idle: func(ctx context.Context) error {
			count, err := s.taskManager().MaintenanceBlockers(ctx)
			if err != nil {
				return err
			}
			if count != 0 {
				return fmt.Errorf("owner has pending background tasks")
			}
			return nil
		},
		Caller: func(ctx context.Context, kind, reference string) (*db.Session, error) {
			if s.sessions == nil {
				return nil, platforms.ErrHistoryUnavailable
			}
			return s.sessions.LookupLocalCaller(ctx, kind, reference)
		},
		Ready: func(id string) bool {
			remote, _ := platforms.SplitPlatformID(id)
			return remote != "" || s.historyIngest == nil || s.historyIngest.InitialImportReady(id)
		},
	})
}

// storedCleanupSessions is nil without conversation history.
func (s *Server) storedCleanupSessions() *worktreecleanup.StoredSessions {
	if s.historyAnalytics == nil || s.stateDB == nil {
		return nil
	}
	catalog, err := sessioncatalog.New(s.stateDB)
	if err != nil {
		return nil
	}
	return &worktreecleanup.StoredSessions{
		History: s.historyAnalytics.Store, Catalog: catalog, Owner: s.historyOwner, Halts: s.stateDB.SessionHalts,
		Connection: func(ctx context.Context, platform, source string) (string, error) {
			if s.connectionStore == nil {
				return "", nil
			}
			id, err := s.connectionStore.SourceConnection(ctx, platform, source)
			if errors.Is(err, platformconnections.ErrNotFound) {
				return "", nil
			}
			return id, err
		},
	}
}

func (s *Server) beginWorktreeSessionActivity(ctx context.Context, p platforms.Platform, id string) (context.Context, func(), error) {
	return s.worktreeCleanupModule().BeginSession(ctx, p, id)
}

func (s *Server) beginWorktreeDirectoryActivity(ctx context.Context, dir string) (context.Context, func(), error) {
	return s.worktreeCleanupModule().BeginDirectory(ctx, dir)
}

func (s *Server) worktreeDirectoryLease(ctx context.Context, dir string) (context.Context, func()) {
	return s.stateDB.WorktreeActivity(ctx, state.DirectoryScope(state.LocalRemoteID, dir))
}

func (s *Server) beginWorktreePlatformDirectoryActivity(ctx context.Context, p platforms.Platform, dir string) (context.Context, func(), error) {
	owner, _ := platforms.SplitPlatformID(string(p.ID()))
	return s.worktreeCleanupModule().BeginOwnerDirectory(ctx, owner, dir)
}

func (s *Server) admitWorktreeRollback(ctx context.Context, path string) (context.Context, func(), error) {
	return s.worktreeCleanupModule().AdmitRollback(ctx, path)
}

func (s *Server) admitWorktreeCleanup(ctx context.Context, req hostsvc.CleanupWorktreeRequest) (context.Context, func(), error) {
	return s.worktreeCleanupModule().AdmitCleanup(ctx, req)
}

func (s *Server) admitWorktreeRemoval(ctx context.Context, req hostsvc.WorktreeRemovalRequest) (context.Context, func(), error) {
	return s.worktreeCleanupModule().AdmitRemoval(ctx, req)
}

func (s *Server) recordWorktreeRemoval(ctx context.Context, checkpoint hostsvc.WorktreeCheckpoint, remove func() error) error {
	return s.worktreeCleanupModule().RecordRemoval(ctx, checkpoint, remove)
}
