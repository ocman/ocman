package server

import (
	"context"
	"fmt"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

func (s *Server) setupArchiveWatermark(ctx context.Context, platform, id string) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	p, ok := s.adapterForSession(ctx, platform, id)
	if !ok {
		return 0, fmt.Errorf("session owner unavailable")
	}
	row, err := platforms.ReadSessionMetadata(ctx, p, id)
	if err != nil {
		return 0, err
	}
	if row == nil {
		return 0, fmt.Errorf("session update watermark unavailable")
	}
	// A session whose first prompt never ran can have a stored header without an
	// update time. Use the minimum watermark so any later activity resurfaces it.
	return max(row.TimeUpdated, 1), nil
}

func (s *Server) holdArchivedSetup(ctx context.Context, sessions []db.Session) error {
	if s.stateDB == nil || len(sessions) == 0 {
		return nil
	}
	pending, err := s.sessionLifecycleModule().ArchivedSetupIDs(ctx)
	if err != nil {
		return err
	}
	for i := range sessions {
		row := &sessions[i]
		if pending[row.ID] && !row.PendingPermission && !row.PendingQuestion {
			row.Archived = true
		}
	}
	return nil
}

func (s *Server) shouldResurfaceSession(ctx context.Context, session db.Session, archivedAt int64, mode string) bool {
	if !db.ShouldResurfaceSession(session, archivedAt, mode) {
		return false
	}
	if session.PendingPermission || session.PendingQuestion {
		return true
	}
	return !s.sessionLifecycleModule().SetupPending(ctx, session.ID)
}
