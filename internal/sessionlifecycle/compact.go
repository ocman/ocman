package sessionlifecycle

import (
	"context"
	"errors"
	"time"

	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/platforms"
	log "github.com/sirupsen/logrus"
)

// detachedCompactTimeout bounds a compaction nobody waits for anymore.
const detachedCompactTimeout = 10 * time.Minute

// CompactDetached compacts a session on a joined worker. Some platforms answer
// only once the summary is written, which can outlast a caller such as an MCP
// client. It returns the platform's answer, or nil when the platform is still
// compacting after grace; a later failure is logged. release runs once, when
// the platform has answered.
func (m *Module) CompactDetached(ctx context.Context, platform string, req platforms.CompactRequest, grace time.Duration, release func()) error {
	result, abandoned := make(chan error), make(chan struct{})
	defer close(abandoned)
	// Keep the conversation binding in ctx, but not the caller's cancellation.
	detached := context.WithoutCancel(ctx)
	started := m.workers.Go(func(lifetime context.Context) {
		workCtx, cancel := context.WithTimeout(detached, detachedCompactTimeout)
		defer cancel()
		defer context.AfterFunc(lifetime, cancel)()
		err := errors.New("compaction panicked")
		module.RunWithRecover("session-compact", func() { err = m.d.Sessions().Compact(workCtx, platform, req) })
		release()
		select {
		case result <- err:
		case <-abandoned:
			if err != nil && lifetime.Err() == nil {
				log.WithContext(workCtx).WithError(err).WithFields(log.Fields{"session_id": req.SessionID, "platform": platform}).Warn("session compaction failed")
			}
		}
	})
	if !started {
		release()
		return context.Canceled
	}
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case err := <-result:
		return err
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
