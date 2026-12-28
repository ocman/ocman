package mcp

import (
	"context"
	"errors"
	"strings"
	"time"

	mcplib "github.com/mark3labs/mcp-go/mcp"
	"github.com/ocman/ocman/internal/platforms"
)

// Upkeep refusals. Their text is shown to the calling agent.
var (
	ErrCompactUnverifiedCaller = errors.New("compact requires a verified calling session; only the session that created the target may compact it")
	ErrCompactNotCreator       = errors.New("the calling session did not create this session, so it may not compact it; ask the user to compact it in ocman")
	ErrCompactSelf             = errors.New("a session cannot compact itself, because this call is part of its running turn; ask the user to compact it in ocman")
	ErrCompactBusy             = errors.New("session is busy; compact it after its turn finishes, for example after wait reports it settled")
	ErrCompactUnsupported      = errors.New("the session's platform does not support compacting")
	ErrCompactNoModel          = errors.New("session has no reply with a known model yet, so there is nothing to compact")
	ErrForkUnverifiedCaller    = errors.New("the calling session could not be verified, so nothing was forked; do not retry without caller context")
	ErrForkUnsupported         = errors.New("the session's platform does not support forking")
	ErrForkMessageUnsupported  = errors.New("the session's platform can only fork the whole session; omit message_id")
	// ErrForkUncertain marks a failed fork that may exist anyway. It is a
	// failure, so it is not one of UpkeepRefusals.
	ErrForkUncertain   = errors.New("the fork's outcome is unknown and it may exist; look for it with list before forking again")
	ErrSnoozeNotFuture = errors.New("until must be in the future")
)

// UpkeepRefusals are ordinary answers, not failures worth logging.
var UpkeepRefusals = []error{
	ErrCompactUnverifiedCaller, ErrCompactNotCreator, ErrCompactSelf, ErrCompactBusy, ErrCompactUnsupported, ErrCompactNoModel,
	ErrForkUnverifiedCaller, ErrForkUnsupported, ErrForkMessageUnsupported, ErrSnoozeNotFuture,
}

const (
	errUntilFormat  = "until must be an RFC 3339 time with a UTC offset, for example 2030-01-31T09:00:00+01:00"
	errSessionBusy  = "the session or its platform is busy; nothing was changed, retry shortly"
	errForkRejected = "the platform refused to fork this session; it may be busy or have no messages yet"

	errSessionOwnedElsewhere = "another process on the session's machine is using this session; nothing was changed. Ask the user to close it there before you retry"
)

// CompactingSession acknowledges that the compaction was handed to the platform.
type CompactingSession struct {
	Platform   string `json:"platform"`
	SessionID  string `json:"session_id"`
	Compacting bool   `json:"compacting"`
}

// ForkedSession identifies the new session.
type ForkedSession struct {
	Platform  string `json:"platform"`
	SessionID string `json:"session_id"`
}

// SnoozedSession reports the snooze state after a snooze or unsnooze.
type SnoozedSession struct {
	Platform  string `json:"platform"`
	SessionID string `json:"session_id"`
	Snoozed   bool   `json:"snoozed"`
	// Until is the deadline in RFC 3339, in UTC.
	Until string `json:"until,omitempty"`
}

type sessionUpkeeper interface {
	CompactSession(ctx context.Context, platform, sessionID string, caller *SessionCaller) (CompactingSession, error)
	// ForkSession returns the new session together with an error when the fork
	// exists but its creator could not be saved.
	ForkSession(ctx context.Context, platform, sessionID, messageID string, caller *SessionCaller) (ForkedSession, error)
	SnoozeSession(ctx context.Context, platform, sessionID string, until time.Time) (SnoozedSession, error)
	UnsnoozeSession(ctx context.Context, platform, sessionID string) (SnoozedSession, error)
}

func (t *sessionTools) upkeep(ctx context.Context, req mcplib.CallToolRequest, action string) *mcplib.CallToolResult {
	svc, ok := t.svc.(sessionUpkeeper)
	if !ok {
		return mcplib.NewToolResultError("session upkeep is unavailable")
	}
	platform, id, err := sessionTargetArgs(req)
	if err != nil {
		return mcplib.NewToolResultError(err.Error())
	}
	var result any
	switch action {
	case "snooze":
		until, parseErr := time.Parse(time.RFC3339, strings.TrimSpace(req.GetString("until", "")))
		if parseErr != nil {
			return mcplib.NewToolResultError(errUntilFormat)
		}
		result, err = svc.SnoozeSession(ctx, platform, id, until)
	case "unsnooze":
		result, err = svc.UnsnoozeSession(ctx, platform, id)
	default:
		caller, callerErr := SessionCallerFromRequest(req)
		if callerErr != nil {
			return mcplib.NewToolResultError(callerErr.Error())
		}
		if action == "fork" {
			return t.fork(ctx, req, svc, platform, id, caller)
		}
		result, err = svc.CompactSession(ctx, platform, id, caller)
	}
	if err != nil {
		return superviseError(err)
	}
	return toolResultJSON(result)
}

func (t *sessionTools) fork(ctx context.Context, req mcplib.CallToolRequest, svc sessionUpkeeper, platform, id string, caller *SessionCaller) *mcplib.CallToolResult {
	messageID := ""
	// A malformed message ID must not silently fork the whole session.
	if value, present := req.GetArguments()["message_id"]; present {
		text, ok := value.(string)
		if messageID = strings.TrimSpace(text); !ok || messageID == "" {
			return mcplib.NewToolResultError("message_id must be a non-empty string")
		}
	}
	forked, err := svc.ForkSession(ctx, platform, id, messageID, caller)
	var pending *platforms.CreationPendingError
	switch {
	case err != nil && forked.SessionID != "":
		return mcplib.NewToolResultError("session " + forked.SessionID + " was forked, but saving its creator link failed; do not fork again\n" + t.sessionDashboardURL(forked.SessionID, forked.Platform))
	case errors.As(err, &pending):
		return mcplib.NewToolResultError("the fork's outcome is uncertain: session " + pending.SessionID + " may exist; check it with get, and do not fork again without asking the user")
	case errors.Is(err, ErrForkUncertain):
		return mcplib.NewToolResultError(ErrForkUncertain.Error())
	case errors.Is(err, platforms.ErrCreationRejected) && !errors.Is(err, platforms.ErrSessionOwnedElsewhere) && !errors.Is(err, platforms.ErrPlatformUnreachable) && !errors.Is(err, platforms.ErrNotFound) && !errors.Is(err, platforms.ErrUnsupported):
		return mcplib.NewToolResultError(errForkRejected)
	case errors.Is(err, ErrInvalidSessionCreate):
		return mcplib.NewToolResultError(err.Error())
	case err != nil:
		return superviseError(err)
	}
	return toolResultJSON(struct {
		ForkedSession
		URL string `json:"url"`
	}{forked, t.sessionDashboardURL(forked.SessionID, forked.Platform)})
}

var upkeepActions = []sessionAction{
	{name: "compact", description: "Summarizes the history of a session the calling session created, to free its context, like the dashboard's /compact. Only the verified creator may compact a session; a session cannot compact itself. A busy session is refused. compacting true means the platform accepted it or is still working; a failure after five seconds is only logged, so call wait, then get if you need to confirm it.", example: `{"action":"compact","session_id":"ocm_child"}`, required: []string{"session_id"}, optional: []string{"platform"}, output: "{platform, session_id, compacting: true}"},
	{name: "fork", description: "Copies a session's history into a new, independent session on the same platform, machine and directory. It starts no turn; use send to continue in the fork. With message_id, an ID from get, only the history before that message is copied, where the platform supports it. The verified calling session is saved as creator. Render the returned url as a clickable Markdown link for the user.", example: `{"action":"fork","session_id":"ocm_1"}`, required: []string{"session_id"}, optional: []string{"platform", "message_id"}, output: "{platform, session_id, url}"},
	{name: "snooze", description: "Hides a session, which may be the calling session, until a time. It returns within a minute of the deadline. until is an RFC 3339 time with a UTC offset, in the future. Unlike archive, activity does not bring it back early, so a busy session is snoozed immediately. Snoozing again replaces the deadline, and a pending deferred archive is cancelled.", example: `{"action":"snooze","session_id":"ocm_1","until":"2030-01-31T09:00:00+01:00"}`, required: []string{"session_id", "until"}, optional: []string{"platform"}, output: "{platform, session_id, snoozed: true, until}, with until in UTC"},
	{name: "unsnooze", description: "Brings a snoozed session back now. A session that is not snoozed is left as it is; use unarchive for an archived one.", example: `{"action":"unsnooze","session_id":"ocm_1"}`, required: []string{"session_id"}, optional: []string{"platform"}, output: "{platform, session_id, snoozed: false}"},
}

var (
	untilArgument = mcplib.WithString("until", mcplib.Description("snooze: when the session returns, as an RFC 3339 time with a UTC offset."))

	upkeepRules = []string{
		"compact, fork, snooze and unsnooze change state; fork, snooze and unsnooze only when the user asks; compact also to maintain a session you created",
		"compact: needs the caller identity ocman receives from managed sessions; arguments cannot supply it. The session keeps its transcript, but its agent continues from a summary",
		"fork: the copy has its own history but shares the original's directory and files. Some platforms copy the history when the fork gets its first message, including turns the original ran until then",
		"snooze: read the current time before computing until; ocman does not accept relative times or times without an offset",
	}
	upkeepErrors = func() []string {
		out := []string{"session upkeep is unavailable", "until is required", errUntilFormat, "message_id must be a non-empty string", ErrForkUncertain.Error(), errForkRejected, errSessionBusy, errSessionOwnedElsewhere}
		for _, err := range UpkeepRefusals {
			out = append(out, err.Error())
		}
		return out
	}()
)
