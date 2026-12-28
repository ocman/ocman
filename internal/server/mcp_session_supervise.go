package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/ocman/ocman/internal/convevents/v1map"
	"github.com/ocman/ocman/internal/db"
	internalmcp "github.com/ocman/ocman/internal/mcp"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/identity"
	log "github.com/sirupsen/logrus"
)

const (
	maxPendingPrompts  = 10
	maxPendingListed   = 10  // patterns, questions and options per prompt
	maxPendingText     = 500 // runes per text
	sessionPromptsTime = 5 * time.Second
	sessionStopTime    = 30 * time.Second
)

// Variables so tests need not wait in real time.
var (
	// waitConfirm is how long an outcome must hold before a wait returns it. It
	// covers a prompt that was accepted but not started, a queued follow-up
	// starting after an idle edge, and auto-approve picking up a permission.
	waitConfirm = 1500 * time.Millisecond
	// waitUnanswered replaces waitConfirm while the newest message is the
	// user's: its turn is probably still starting. It stays below the shortest
	// timeout, so repeated short waits still settle.
	waitUnanswered = 4 * time.Second
	// waitBackstop re-reads without an event, for a lost event or a prompt
	// raised by a subagent, whose events name the subagent.
	waitBackstop = 5 * time.Second
	// waitMinReadGap bounds reads while a busy session streams changes.
	waitMinReadGap = 500 * time.Millisecond
)

// supervisedSession is one session's resolved execution. After a platform
// switch, public still names the conversation while id names its execution.
type supervisedSession struct {
	adapter              platforms.Platform
	platform, id, public string
	switched             bool
}

// sessionSnapshot is one read of a session's turn and prompts.
type sessionSnapshot struct {
	status     db.SessionStatus
	unanswered bool  // the newest message is, or may be, the user's
	asked      int64 // when the user's newest message was created, if known
	prompts    internalmcp.PendingPrompts
}

func (s sessionSnapshot) running() bool {
	return s.status == db.StatusBusy || s.status == db.StatusLimited
}

// state keeps ocman's internal names for a finished turn off the tool's wire.
func (s sessionSnapshot) state() string {
	switch s.status {
	case db.StatusBusy, db.StatusLimited, db.StatusError, db.StatusInterrupted:
		return string(s.status)
	}
	return "idle"
}

// SessionPrompts lists what the session is waiting for. It never answers.
func (s sessionMCPService) SessionPrompts(ctx context.Context, platform, id string) (prompts internalmcp.PendingPrompts, err error) {
	defer func() { logSuperviseError(ctx, "reading session prompts", platform, id, err) }()
	ctx, cancel := context.WithTimeout(ctx, sessionPromptsTime)
	defer cancel()
	target, err := s.superviseTarget(ctx, platform, id)
	if err != nil {
		return internalmcp.PendingPrompts{}, err
	}
	snapshot, err := s.sessionSnapshot(ctx, target)
	return snapshot.prompts, err
}

// WaitSession blocks until the session settles, needs the user or timeout
// passes. Broadcast events, which also carry remote owners' changes, trigger
// each re-read.
func (s sessionMCPService) WaitSession(ctx context.Context, platform, id string, timeout time.Duration) (result internalmcp.SessionWait, err error) {
	defer func() { logSuperviseError(ctx, "waiting for session", platform, id, err) }()
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// Shutdown must not wait for a wait.
	defer context.AfterFunc(s.server.lifetime(), cancel)()

	// Subscribe before the first read so no change falls in between.
	sub, unsub := s.server.subscribeWait()
	defer unsub()

	var last internalmcp.SessionWait
	var outcome string
	var since time.Time
	for {
		// A platform switch moves the conversation to another execution.
		target, err := s.superviseTarget(waitCtx, platform, id)
		var snapshot sessionSnapshot
		if err == nil {
			snapshot, err = s.sessionSnapshot(waitCtx, target)
		}
		if err == nil && !snapshot.running() && snapshot.asked > 0 {
			var failed bool
			if failed, err = s.turnFailed(waitCtx, target, snapshot.asked); failed {
				snapshot.status, snapshot.unanswered = db.StatusError, false
			}
		}
		if waitCtx.Err() != nil {
			return waitEnded(ctx, waitCtx, last)
		}
		if err != nil {
			return internalmcp.SessionWait{}, err
		}
		last = internalmcp.SessionWait{Platform: target.platform, SessionID: target.public, State: snapshot.state(), PendingPrompts: snapshot.prompts}
		now, next := time.Now(), waitBackstop
		if snapshot.running() && !snapshot.prompts.NeedsUser {
			outcome = ""
		} else {
			if key := fmt.Sprint(last.State, last.NeedsUser); outcome != key {
				outcome, since = key, now
			}
			confirm := waitConfirm
			if snapshot.unanswered && !snapshot.prompts.NeedsUser {
				confirm = waitUnanswered
			}
			if next = confirm - now.Sub(since); next <= 0 {
				return last, nil
			}
		}
		if !waitForChange(waitCtx, sub, target, now, next) {
			return waitEnded(ctx, waitCtx, last)
		}
	}
}

// waitEnded tells a passed timeout from a cancelled call or server shutdown.
func waitEnded(ctx, waitCtx context.Context, last internalmcp.SessionWait) (internalmcp.SessionWait, error) {
	if ctx.Err() != nil {
		return internalmcp.SessionWait{}, ctx.Err()
	}
	if last.SessionID == "" || !errors.Is(waitCtx.Err(), context.DeadlineExceeded) {
		return internalmcp.SessionWait{}, waitCtx.Err()
	}
	last.TimedOut = true
	return last, nil
}

// subscribeWait returns a nil subscriber when too many waits already listen;
// such a wait only uses the backstop.
func (s *Server) subscribeWait() (*broadcastSub, func()) {
	if s.broadcastHub == nil {
		return nil, func() {}
	}
	return s.broadcastHub.subscribeWait()
}

// waitForChange returns true when the session may have changed or after d, and
// false when ctx ended.
func waitForChange(ctx context.Context, sub *broadcastSub, target supervisedSession, read time.Time, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	var events <-chan broadcastEvent
	var wake <-chan struct{}
	if sub != nil {
		events, wake = sub.ch, sub.wake
	}
	for changed := false; !changed; {
		select {
		case <-ctx.Done():
			return false
		case <-timer.C:
			return true
		case ev := <-events:
			changed = target.changedBy(ev)
		case <-wake:
			changed = slices.ContainsFunc(sub.takeBatch(), target.changedBy)
		}
	}
	// Events meanwhile stay buffered and at most cause one more read.
	gap := time.NewTimer(time.Until(read.Add(min(d, waitMinReadGap))))
	defer gap.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-gap.C:
		return true
	}
}

func (t supervisedSession) changedBy(ev broadcastEvent) bool {
	switch ev.event {
	case "ocman.permission.flagged", "ocman.permission.resolved", "ocman.question.resolved":
		return true // may name a subagent
	case "ocman.session.idle", "ocman.session.changed":
	default:
		return false
	}
	var change struct {
		SessionID string `json:"sessionID"`
	}
	return json.Unmarshal(ev.data, &change) == nil && (change.SessionID == t.id || change.SessionID == t.public)
}

// StopSession aborts the current turn of a session the caller created. The
// creator saved at launch decides; platform and session arguments never do.
func (s sessionMCPService) StopSession(ctx context.Context, platform, id string, caller *internalmcp.SessionCaller) (result internalmcp.StoppedSession, err error) {
	defer func() { logSuperviseError(ctx, "stopping session", platform, id, err) }()
	ctx, target, release, err := s.createdTarget(ctx, platform, id, caller, creatorRule{unverified: internalmcp.ErrStopUnverifiedCaller, notCreator: internalmcp.ErrStopNotCreator})
	if err != nil {
		return internalmcp.StoppedSession{}, err
	}
	defer release()
	// As for the Stop button, a dropped connection must not cancel the stop.
	stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sessionStopTime)
	defer cancel()
	if err := s.server.sessions.Abort(stopCtx, target.platform, platforms.AbortRequest{SessionID: target.id}); err != nil {
		return internalmcp.StoppedSession{}, err
	}
	return internalmcp.StoppedSession{Platform: target.platform, SessionID: target.public, Stopped: true}, nil
}

// creatorRule holds an action's refusals. A nil self applies the creator rule to
// the calling session too.
type creatorRule struct{ unverified, notCreator, self error }

// createdTarget resolves a session only its verified creator may change. The
// returned release ends the conversation lock, which keeps a platform switch
// from moving the session between the check and the change.
func (s sessionMCPService) createdTarget(ctx context.Context, platform, id string, caller *internalmcp.SessionCaller, rule creatorRule) (context.Context, supervisedSession, func(), error) {
	if caller == nil || s.server.stateDB == nil {
		return ctx, supervisedSession{}, nil, rule.unverified
	}
	row, err := s.server.sessions.LookupLocalCaller(ctx, caller.Kind, caller.SessionID)
	if err != nil {
		return ctx, supervisedSession{}, nil, cmp.Or(ctx.Err(), rule.unverified)
	}
	ctx, target, release, err := s.lockedTarget(ctx, platform, id)
	if err != nil {
		return ctx, supervisedSession{}, nil, err
	}
	if rule.self != nil {
		var root string
		if root, err = s.conversationRoot(ctx, row.ID); err == nil && root == target.public {
			err = rule.self
		}
	}
	if err == nil {
		var created bool
		if created, err = s.createdBy(ctx, target, row.ID); err == nil && !created {
			err = rule.notCreator
		}
	}
	if err != nil {
		release()
		return ctx, supervisedSession{}, nil, err
	}
	return ctx, target, release, nil
}

// lockedTarget resolves a session's active execution under its conversation lock.
func (s sessionMCPService) lockedTarget(ctx context.Context, platform, id string) (context.Context, supervisedSession, func(), error) {
	ctx, route, execution, _, release, err := s.activeBinding(ctx, platform, id)
	if errors.Is(err, errSessionMutationInProgress) {
		err = internalmcp.ErrSessionChanging
	}
	if err != nil {
		return ctx, supervisedSession{}, nil, err
	}
	target, err := s.superviseTarget(ctx, route, execution)
	if err != nil {
		release()
		return ctx, supervisedSession{}, nil, err
	}
	return ctx, target, release, nil
}

// createdBy reports whether callerID, a session on this machine, created the
// target. Creator links name the original connection and public ID, and a
// caller that switched platform since launch is still the same conversation.
func (s sessionMCPService) createdBy(ctx context.Context, target supervisedSession, callerID string) (bool, error) {
	platform := target.platform
	if target.switched {
		original, err := s.server.handoffModule().Original(ctx, target.public)
		if err != nil {
			return false, err
		}
		platform = original
	}
	creator, err := s.server.stateDB.GetSessionCreator(ctx, platform, target.public)
	if err != nil || creator == nil || isRemotePlatformID(creator.CreatorPlatform) {
		return false, err
	}
	creatorRoot, err := s.conversationRoot(ctx, creator.CreatorSessionID)
	if err != nil {
		return false, err
	}
	callerRoot, err := s.conversationRoot(ctx, callerID)
	return err == nil && creatorRoot == callerRoot, err
}

func (s sessionMCPService) conversationRoot(ctx context.Context, id string) (string, error) {
	a, err := s.server.handoffModule().Active(ctx, id)
	if err != nil || a.Root == "" {
		return id, err
	}
	return a.Root, nil
}

// superviseTarget resolves a session to its active execution without reading
// its history. A disconnected machine fails; it is never searched elsewhere.
func (s sessionMCPService) superviseTarget(ctx context.Context, platform, id string) (supervisedSession, error) {
	segment, platform, id, err := s.readBinding(ctx, platform, id)
	if err != nil {
		return supervisedSession{}, err
	}
	if identity.IsSessionID(id) || s.server.sessions.CanonicalSessionReferences(platform) {
		info, err := s.server.sessions.LookupSessionReference(ctx, platform, id)
		if err != nil {
			return supervisedSession{}, err
		}
		platform, id = s.identityPlatform(ctx, info), s.server.sessions.CoreSessionReference(info)
	}
	target := supervisedSession{platform: platform, id: id, public: cmp.Or(segment.Root, id), switched: segment.Root != ""}
	if platform == "" {
		adapter, _, err := s.findSession(ctx, id, 0)
		if err != nil {
			return supervisedSession{}, err
		}
		target.adapter, target.platform = adapter, string(adapter.ID())
		return target, nil
	}
	adapter, ok := s.server.registry.Get(platforms.ID(platform))
	switch {
	case ok:
		target.adapter = adapter
		return target, nil
	case isRemotePlatformID(platform):
		return supervisedSession{}, platforms.ErrRemoteOffline
	}
	return supervisedSession{}, platforms.ErrNotFound
}

func (s sessionMCPService) sessionSnapshot(ctx context.Context, target supervisedSession) (sessionSnapshot, error) {
	var snapshot sessionSnapshot
	lifecycle, err := readLifecycle(ctx, target.adapter, target.id)
	if err != nil {
		return snapshot, err
	}
	snapshot.status = lifecycle.Status
	// An older remote does not report the role.
	snapshot.unanswered = lifecycle.LatestMessageRole == "user" || lifecycle.LatestMessageRole == ""
	if lifecycle.LatestMessageRole == "user" {
		snapshot.asked = lifecycle.LatestMessageCreated
	}
	snapshot.prompts, err = s.pendingPrompts(ctx, target, snapshot.running())
	return snapshot, err
}

// turnFailed reports whether the turn asked for at the given time failed
// before any reply. The lifecycle calls such a turn finished. Failures are
// stored by the owner, and a remote one adds them to the detail it serves. An
// unreadable history leaves the lifecycle's status in place.
func (s sessionMCPService) turnFailed(ctx context.Context, target supervisedSession, asked int64) (bool, error) {
	if !isRemotePlatformID(target.platform) {
		if s.server.stateDB == nil {
			return false, nil
		}
		failures, err := s.server.stateDB.TurnFailures(ctx, target.platform, target.id, asked)
		if err != nil && ctx.Err() == nil {
			log.WithContext(ctx).WithError(err).WithField("session_id", target.id).Warn("could not read turn failures")
		}
		return len(failures) > 0, nil
	}
	detail, err := target.adapter.Session(ctx, target.id, 1, 0)
	if err != nil {
		return false, ownerLost(ctx, target)
	}
	if detail == nil {
		return false, nil
	}
	return slices.ContainsFunc(detail.Parts, func(part db.Part) bool {
		var data struct {
			Type string `json:"type"`
		}
		return part.TimeCreated >= asked && json.Unmarshal(part.Data, &data) == nil && data.Type == "turn-failure"
	}), nil
}

// ownerLost returns an error when a remote owner is gone. Call it after any
// other failed read: a remote reports a stopped process and a lost connection
// alike, but its lifecycle needs only the connection.
func ownerLost(ctx context.Context, target supervisedSession) error {
	if !isRemotePlatformID(target.platform) {
		return nil
	}
	_, err := readLifecycle(ctx, target.adapter, target.id)
	return err
}

// readLifecycle prefers the bounded read; an older remote only has the row.
func readLifecycle(ctx context.Context, adapter platforms.Platform, id string) (*platforms.SessionLifecycle, error) {
	if reader, ok := adapter.(platforms.LifecycleReader); ok {
		lifecycle, err := reader.SessionLifecycle(ctx, id)
		if err == nil && lifecycle == nil {
			return nil, platforms.ErrNotFound
		}
		if !errors.Is(err, platforms.ErrUnsupported) {
			return lifecycle, err
		}
	}
	row, err := platforms.ReadSessionMetadata(ctx, adapter, id)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, platforms.ErrNotFound
	}
	return &platforms.SessionLifecycle{Status: row.Status}, nil
}

// pendingPrompts reads what the session waits for. A failed read of a running
// session is reported as unknown, because it could hide a prompt; a settled
// session whose process is gone waits for nobody, unless its machine is gone.
func (s sessionMCPService) pendingPrompts(ctx context.Context, target supervisedSession, running bool) (internalmcp.PendingPrompts, error) {
	var out internalmcp.PendingPrompts
	permissions, permissionsErr := livePermissions(ctx, target)
	questions, questionsErr := target.adapter.ListQuestions(ctx, target.id)
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	if permissionsErr != nil || questionsErr != nil {
		out.PendingUnknown = running
		if err := ownerLost(ctx, target); err != nil {
			return out, err
		}
	}
	add := func(prompt internalmcp.PendingPrompt, asker string) {
		if asker != target.id && asker != target.public {
			prompt.SessionID = asker
		}
		if len(out.Pending) == maxPendingPrompts {
			out.PendingTruncated = true
			return
		}
		out.Pending = append(out.Pending, prompt)
	}
	row := &db.Session{ID: target.id, Platform: target.platform}
	for _, prompt := range permissions {
		deferred, err := s.server.permissionsDeferred(ctx, target.adapter, row, []platforms.LivePrompt{prompt}, false)
		if err != nil {
			return out, err
		}
		out.NeedsUser = out.NeedsUser || !deferred
		add(internalmcp.PendingPrompt{
			Kind: "permission", Permission: clipText(prompt.StringField("permission")),
			Patterns: clipTexts(prompt.StringsField("patterns"), &out.PendingTruncated), AutoReview: deferred,
		}, prompt.StringField("sessionID"))
	}
	for _, prompt := range questions {
		out.NeedsUser = true
		add(internalmcp.PendingPrompt{Kind: "question", Questions: pendingQuestions(prompt, &out.PendingTruncated)}, prompt.StringField("sessionID"))
	}
	return out, nil
}

// livePermissions asks the owner's running instance, falling back to observed
// prompts. Only the observed remote list carries the judge's decision.
func livePermissions(ctx context.Context, target supervisedSession) ([]platforms.LivePrompt, error) {
	refresher, ok := target.adapter.(platforms.PermissionRefresher)
	if !ok {
		return target.adapter.ListPermissions(ctx, target.id)
	}
	live, err := refresher.RefreshPermissions(ctx, target.id)
	if err == nil && (len(live) == 0 || !isRemotePlatformID(target.platform)) {
		return live, nil
	}
	observed, observedErr := target.adapter.ListPermissions(ctx, target.id)
	if err != nil {
		if errors.Is(err, platforms.ErrUnsupported) {
			err = nil
		}
		return observed, errors.Join(err, observedErr)
	}
	for _, prompt := range live {
		for _, seen := range observed {
			if seen.StringField("id") == prompt.StringField("id") {
				prompt[platforms.NotificationDeferredField] = seen[platforms.NotificationDeferredField]
			}
		}
	}
	return live, observedErr
}

func pendingQuestions(prompt platforms.LivePrompt, cut *bool) []internalmcp.PendingQuestion {
	raw, err := json.Marshal(prompt["questions"])
	if err != nil {
		return nil
	}
	var out []internalmcp.PendingQuestion
	for _, item := range clipList(v1map.QuestionItems(raw), cut) {
		question := internalmcp.PendingQuestion{Header: clipText(item.Header), Question: clipText(item.Question), Multiple: item.Multiple}
		for _, option := range clipList(item.Options, cut) {
			question.Options = append(question.Options, clipText(option.Label))
		}
		out = append(out, question)
	}
	return out
}

// clipList sets cut when it drops values.
func clipList[T any](values []T, cut *bool) []T {
	if len(values) > maxPendingListed {
		*cut = true
		return values[:maxPendingListed]
	}
	return values
}

func clipTexts(values []string, cut *bool) []string {
	var out []string
	for _, value := range clipList(values, cut) {
		out = append(out, clipText(value))
	}
	return out
}

func clipText(value string) string {
	if runes := []rune(value); len(runes) > maxPendingText {
		return string(runes[:maxPendingText]) + "…"
	}
	return value
}

// logSuperviseError records failures the tool reports only in general terms.
// Refusals, unknown sessions and disconnected machines are ordinary answers. An
// uncertain fork is not, whatever caused it. ErrCreationRejected only says that
// nothing was created, so its cause decides.
func logSuperviseError(ctx context.Context, operation, platform, id string, err error) {
	if err == nil || ctx.Err() != nil {
		return
	}
	for _, expected := range append([]error{
		internalmcp.ErrStopUnverifiedCaller, internalmcp.ErrStopNotCreator, internalmcp.ErrSessionChanging, context.Canceled,
		platforms.ErrNotFound, platforms.ErrRemoteOffline, platforms.ErrPlatformUnreachable, platforms.ErrUnsupported,
		platforms.ErrBusy, internalmcp.ErrInvalidSessionCreate,
	}, internalmcp.UpkeepRefusals...) {
		if errors.Is(err, expected) && !errors.Is(err, internalmcp.ErrForkUncertain) {
			return
		}
	}
	var ambiguous internalmcp.AmbiguousSessionError
	if errors.As(err, &ambiguous) {
		return
	}
	log.WithContext(ctx).WithError(err).WithFields(log.Fields{"session_id": id, "platform": platform}).Warn("MCP " + operation + " failed")
}
