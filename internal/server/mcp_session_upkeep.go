package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ocman/ocman/internal/analyticsdata"
	"github.com/ocman/ocman/internal/db"
	internalmcp "github.com/ocman/ocman/internal/mcp"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessionsvc"
	"github.com/ocman/ocman/internal/snooze"
	"github.com/ocman/ocman/internal/state"
)

const (
	sessionForkTime = 60 * time.Second
	unsnoozeTime    = 10 * time.Second
	// defaultCompactGrace is how long compact waits for a platform that answers
	// only once the summary is written.
	defaultCompactGrace = 5 * time.Second
	// compactModelMessages is how far back to look for the session's model.
	compactModelMessages = 20
)

// CompactSession compacts a settled session its creator asks to compact, through
// the mutation behind POST /api/session/{id}/compact.
func (s sessionMCPService) CompactSession(ctx context.Context, platform, id string, caller *internalmcp.SessionCaller) (result internalmcp.CompactingSession, err error) {
	defer func() { logSuperviseError(ctx, "compacting session", platform, id, err) }()
	ctx, target, release, err := s.createdTarget(ctx, platform, id, caller, creatorRule{
		unverified: internalmcp.ErrCompactUnverifiedCaller, notCreator: internalmcp.ErrCompactNotCreator, self: internalmcp.ErrCompactSelf,
	})
	if err != nil {
		return internalmcp.CompactingSession{}, err
	}
	// A running compaction does not keep the lock beyond the grace period, just as
	// a running turn does not: Stop and new messages need it.
	defer release()
	provider, model, err := s.compactModel(ctx, target)
	if err != nil {
		return internalmcp.CompactingSession{}, err
	}
	err = s.server.sessionLifecycleModule().CompactDetached(ctx, target.platform, platforms.CompactRequest{SessionID: target.id, ProviderID: provider, ModelID: model}, cmp.Or(s.server.compactGrace, defaultCompactGrace))
	if err != nil {
		return internalmcp.CompactingSession{}, err
	}
	return internalmcp.CompactingSession{Platform: target.platform, SessionID: target.public, Compacting: true}, nil
}

// compactModel checks that a session can be compacted now and returns the model
// it last ran on, as the dashboard sends it.
func (s sessionMCPService) compactModel(ctx context.Context, target supervisedSession) (provider, model string, err error) {
	// Read the owner first: a lost machine reports no capabilities either.
	lifecycle, err := readLifecycle(ctx, target.adapter, target.id)
	if err != nil {
		return "", "", err
	}
	if !target.adapter.Capabilities().Compact {
		return "", "", internalmcp.ErrCompactUnsupported
	}
	if (sessionSnapshot{status: lifecycle.Status}).running() {
		return "", "", internalmcp.ErrCompactBusy
	}
	detail, err := target.adapter.Session(ctx, target.id, compactModelMessages, 0)
	if err != nil {
		return "", "", err
	}
	if detail == nil {
		return "", "", platforms.ErrNotFound
	}
	for _, message := range slices.Backward(detail.Messages) {
		var data analyticsdata.MessageData
		if json.Unmarshal(message.Data, &data) != nil {
			continue
		}
		if provider, model = analyticsdata.ModelProvider(data); provider != "" && model != "" {
			return provider, model, nil
		}
	}
	provider, model, _ = strings.Cut(detail.DefaultModel, "/")
	if len(detail.Messages) == 0 || provider == "" || model == "" {
		return "", "", internalmcp.ErrCompactNoModel
	}
	return provider, model, nil
}

// ForkSession forks a session through the mutation behind
// POST /api/session/{id}/fork and links the verified caller as creator. As for
// create, a caller that cannot be verified stops the fork.
func (s sessionMCPService) ForkSession(ctx context.Context, platform, id, messageID string, caller *internalmcp.SessionCaller) (result internalmcp.ForkedSession, err error) {
	logCtx := ctx
	defer func() { logSuperviseError(logCtx, "forking session", platform, id, err) }()
	var creator *db.Session
	if caller != nil {
		if creator, err = s.server.sessions.LookupLocalCaller(ctx, caller.Kind, caller.SessionID); err != nil || s.server.stateDB == nil {
			return result, errors.Join(ctx.Err(), internalmcp.ErrForkUnverifiedCaller)
		}
	}
	ctx, target, release, err := s.lockedTarget(ctx, platform, id)
	if err != nil {
		return result, err
	}
	defer release()
	// Read the owner first: a lost machine reports no capabilities either.
	if _, err := readLifecycle(ctx, target.adapter, target.id); err != nil {
		return result, err
	}
	switch caps := target.adapter.Capabilities(); {
	case !caps.Fork:
		return result, internalmcp.ErrForkUnsupported
	case messageID != "" && !caps.ForkAtMessage:
		return result, internalmcp.ErrForkMessageUnsupported
	}
	// A dropped connection must not leave a half-recorded fork, or hide a failed
	// one from the log.
	logCtx = context.WithoutCancel(ctx)
	forkCtx, cancel := context.WithTimeout(logCtx, sessionForkTime)
	defer cancel()
	forked, err := s.server.sessions.Fork(forkCtx, target.platform, platforms.ForkSessionRequest{SessionID: target.id, MessageID: messageID})
	var invalid *sessionsvc.ValidationError
	if errors.As(err, &invalid) {
		return result, fmt.Errorf("%w: %s", internalmcp.ErrInvalidSessionCreate, invalid.Error())
	}
	if err != nil && !nothingForked(err) {
		err = errors.Join(internalmcp.ErrForkUncertain, err)
	}
	if err != nil {
		return result, err
	}
	created, err := s.finalizeCreatedSession(forkCtx, internalmcp.CreatedSession{Platform: target.platform, SessionID: forked.ID}, creator)
	return internalmcp.ForkedSession{Platform: created.Platform, SessionID: created.SessionID}, err
}

// nothingForked reports whether a failed fork certainly created no session. A
// timeout or a lost connection proves nothing: the owner may have forked anyway.
func nothingForked(err error) bool {
	var pending *platforms.CreationPendingError
	if errors.As(err, &pending) {
		return false
	}
	for _, definite := range []error{
		platforms.ErrCreationRejected, platforms.ErrRemoteOffline, platforms.ErrNotRunning,
		platforms.ErrNotFound, platforms.ErrUnsupported, platforms.ErrBusy,
	} {
		if errors.Is(err, definite) {
			return true
		}
	}
	return false
}

// SnoozeSession hides a session until a deadline, through the mutation behind
// POST /api/session/snooze. Activity never ends a snooze, so unlike an archive
// it applies to a busy session at once.
func (s sessionMCPService) SnoozeSession(ctx context.Context, platform, id string, until time.Time) (result internalmcp.SnoozedSession, err error) {
	defer func() { logSuperviseError(ctx, "snoozing session", platform, id, err) }()
	target, key, err := s.snoozeTarget(ctx, platform, id)
	if err != nil {
		return result, err
	}
	deadline := until.UnixMilli()
	err = s.server.snoozeModule().Snooze(ctx, key.Platform, key.SessionID, deadline)
	if errors.Is(err, snooze.ErrNotFuture) {
		err = internalmcp.ErrSnoozeNotFuture
	}
	if err != nil {
		return result, err
	}
	return internalmcp.SnoozedSession{Platform: target.platform, SessionID: key.SessionID, Snoozed: true, Until: time.UnixMilli(deadline).UTC().Format(time.RFC3339Nano)}, nil
}

// UnsnoozeSession brings a snoozed session back like the dashboard, which
// unarchives it. A session that is archived but not snoozed stays archived.
func (s sessionMCPService) UnsnoozeSession(ctx context.Context, platform, id string) (result internalmcp.SnoozedSession, err error) {
	defer func() { logSuperviseError(ctx, "unsnoozing session", platform, id, err) }()
	// Restoring can read the owner while holding the lock every archive needs.
	bounded, cancel := context.WithTimeout(ctx, unsnoozeTime)
	defer cancel()
	target, key, err := s.snoozeTarget(bounded, platform, id)
	if err != nil {
		return result, err
	}
	// Check and restore in one step, so an archive the user sets meanwhile stays.
	unlock := s.server.deferredArchives.lock()
	defer unlock()
	current, err := s.server.stateDB.SessionStateFor(bounded, key.Platform, key.SessionID, state.ProjectKey{})
	if err != nil {
		return result, err
	}
	if current.SnoozedUntil > 0 {
		s.server.deferredArchives.cancelLocked(key.Platform, key.SessionID)
		if err := s.server.writeSessionArchived(bounded, key.Platform, key.SessionID, 0, false); err != nil {
			return result, err
		}
	}
	return internalmcp.SnoozedSession{Platform: target.platform, SessionID: key.SessionID}, nil
}

// snoozeTarget resolves an existing session on a reachable owner and the key its
// user state is stored under. It uses the stored read, because ocman still shows
// snoozed and pinned sessions their platform has deleted.
func (s sessionMCPService) snoozeTarget(ctx context.Context, platform, id string) (supervisedSession, state.Key, error) {
	if s.server.stateDB == nil {
		return supervisedSession{}, state.Key{}, errors.New("state database unavailable")
	}
	target, err := s.superviseTarget(ctx, platform, id)
	if err != nil {
		return target, state.Key{}, err
	}
	if _, err := s.readTarget(ctx, target.platform, target.id); err != nil {
		return target, state.Key{}, err
	}
	key, err := s.server.stateKeyFor(ctx, target.platform, target.id)
	return target, key, err
}
