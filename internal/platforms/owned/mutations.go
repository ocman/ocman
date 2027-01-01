package owned

import (
	"context"
	"errors"
	"strings"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/statev2"
	log "github.com/sirupsen/logrus"
	"golang.org/x/sync/semaphore"
)

func (a *Adapter) SendMessage(ctx context.Context, req platforms.SendMessageRequest) error {
	id, err := a.nativeID(ctx, req.SessionID)
	if err != nil {
		return err
	}
	req.SessionID = id
	return a.native.SendMessage(ctx, req)
}
func (a *Adapter) ExecuteCommand(ctx context.Context, req platforms.ExecuteCommandRequest) error {
	id, err := a.nativeID(ctx, req.SessionID)
	if err != nil {
		return err
	}
	req.SessionID = id
	return a.native.ExecuteCommand(ctx, req)
}
func (a *Adapter) RunShell(ctx context.Context, req platforms.RunShellRequest) error {
	id, err := a.nativeID(ctx, req.SessionID)
	if err != nil {
		return err
	}
	req.SessionID = id
	return a.native.RunShell(ctx, req)
}
func (a *Adapter) RespondPermission(ctx context.Context, req platforms.RespondPermissionRequest) error {
	id, err := a.nativeID(ctx, req.SessionID)
	if err != nil {
		return err
	}
	req.SessionID = id
	return a.native.RespondPermission(ctx, req)
}
func (a *Adapter) RespondQuestion(ctx context.Context, req platforms.RespondQuestionRequest) error {
	id, err := a.nativeID(ctx, req.SessionID)
	if err != nil {
		return err
	}
	req.SessionID = id
	return a.native.RespondQuestion(ctx, req)
}
func (a *Adapter) RejectQuestion(ctx context.Context, req platforms.RejectQuestionRequest) error {
	id, err := a.nativeID(ctx, req.SessionID)
	if err != nil {
		return err
	}
	req.SessionID = id
	return a.native.RejectQuestion(ctx, req)
}
func (a *Adapter) Abort(ctx context.Context, req platforms.AbortRequest) error {
	id, err := a.nativeID(ctx, req.SessionID)
	if err != nil {
		return err
	}
	req.SessionID = id
	return a.native.Abort(ctx, req)
}
func (a *Adapter) RenameSession(ctx context.Context, req platforms.RenameSessionRequest) error {
	id, err := a.nativeID(ctx, req.SessionID)
	if err != nil {
		return err
	}
	canonical := req.SessionID
	// Overlapping renames must be stored in the order the platform took them.
	lock, _ := a.renames.LoadOrStore(canonical, semaphore.NewWeighted(1))
	turn := lock.(*semaphore.Weighted)
	if err := turn.Acquire(ctx, 1); err != nil {
		return err
	}
	defer turn.Release(1)
	// The platform decides whether an automatic title applies, so only a
	// rename that always applies is stored without rereading it.
	store := func() error { return nil }
	if !req.OnlyIfUntitled {
		store = a.titleWriter(ctx, canonical, strings.TrimSpace(req.Title))
	}
	req.SessionID = id
	if err := a.native.RenameSession(ctx, req); err != nil {
		return err
	}
	if err := store(); err != nil {
		log.WithContext(ctx).WithError(err).WithField("session_id", canonical).Warn("storing renamed session title; waiting for ingestion")
	}
	a.MarkSessionDirty(canonical)
	return nil
}

// titleWriter makes an accepted rename readable at once. Ingestion can lag until
// a running turn ends, and a list read meanwhile would restore the old title.
// Call it before the platform renames: an import that commits after this read
// may already hold a newer title, so the write then leaves the row to ingestion.
func (a *Adapter) titleWriter(ctx context.Context, id, title string) func() error {
	key, err := a.storedKey(ctx, id)
	var s statev2.Session
	if err == nil {
		s, err = a.history.SessionState(ctx, key)
	}
	return func() error {
		if err != nil || s.Revision == 0 || s.Title == title {
			return err // without a stored row, the first import brings the title
		}
		s.Title = title
		_, err := a.history.Commit(ctx, statev2.Batch{Session: s, ExpectedRevision: s.Revision})
		if errors.Is(err, statev2.ErrConflict) {
			return nil
		}
		return err
	}
}
func (a *Adapter) PermissionRules(ctx context.Context, id string) ([]platforms.PermissionRule, error) {
	nativeID, err := a.nativeID(ctx, id)
	if err != nil {
		return nil, err
	}
	return a.native.PermissionRules(ctx, nativeID)
}
func (a *Adapter) SetPermissionRules(ctx context.Context, req platforms.SetPermissionRulesRequest) error {
	id, err := a.nativeID(ctx, req.SessionID)
	if err != nil {
		return err
	}
	req.SessionID = id
	return a.native.SetPermissionRules(ctx, req)
}
func (a *Adapter) Compact(ctx context.Context, req platforms.CompactRequest) error {
	id, err := a.nativeID(ctx, req.SessionID)
	if err != nil {
		return err
	}
	req.SessionID = id
	return a.native.Compact(ctx, req)
}
func (a *Adapter) MoveSession(ctx context.Context, req platforms.MoveSessionRequest) error {
	id, err := a.nativeID(ctx, req.SessionID)
	if err != nil {
		return err
	}
	req.SessionID = id
	return a.native.MoveSession(ctx, req)
}
