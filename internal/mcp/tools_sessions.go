package mcp

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"time"

	mcplib "github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessioncatalog"
)

type sessionService interface {
	ListSessions(context.Context, string) ([]db.Session, error)
	GetSession(context.Context, string, string, int) (*platforms.SessionDetail, error)
	// SearchSessionText searches this owner's stored user and assistant text
	// shown in the conversation, of sessions updated since the unix-ms cutoff
	// and of the within sessions only, so ineligible sessions cannot use up
	// the match cap.
	SearchSessionText(ctx context.Context, query, directory string, since int64, within []db.Session) ([]db.TextMatch, error)
}

type sessionLookupResult struct {
	db.Session
	URL     string         `json:"url"`
	Matches []db.TextMatch `json:"matches,omitempty"`
}

func (t *sessionTools) sessionDashboardURL(id, platform string) string {
	path := "/session/" + url.PathEscape(id)
	if sessioncatalog.IsID(id) {
		if owner, _ := platforms.SplitPlatformID(platform); owner == "" {
			if t.ownerID == "" || platform == "" {
				return path
			}
			platform = platforms.CompoundPlatformID(t.ownerID, platform)
		}
		return path + "?ownerPlatform=" + url.QueryEscape(platform)
	}
	return path + "?platform=" + url.QueryEscape(platform)
}

const maxMatchesPerSession = 5

// AmbiguousSessionError reports a platform-less lookup that matched a session
// ID on more than one platform; the caller must pass one of Platforms.
type AmbiguousSessionError struct{ Platforms []string }

func (e AmbiguousSessionError) Error() string {
	return "session_id exists on multiple platforms (" + strings.Join(e.Platforms, ", ") + "); pass platform"
}

type sessionTools struct {
	svc     sessionService
	ownerID string
}

type sessionAction struct {
	name, description, example string
	required, optional         []string
	output                     string
}

var sessionActions = append([]sessionAction{
	{name: "help", description: "Describes every available session action.", example: `{"action":"help"}`, output: "Session action documentation"},
	{name: "list", description: "Lists recent sessions, newest first, optionally scoped to one directory. since_days keeps sessions updated in the last N days (1-365). origin selects and exclude_origin drops comma-separated creation origins such as user, routine, plugin and external. Plugin sessions are hidden unless origin names plugin; for example exclude_origin \"routine\" still hides plugin sessions, while origin \"plugin\" shows only them. Filters apply before limit. Rows are compact by default; detail true returns full Session metadata including costs and read state.", example: `{"action":"list","since_days":2,"exclude_origin":"plugin,routine","limit":50}`, optional: []string{"directory", "limit", "since_days", "origin", "exclude_origin", "detail"}, output: "{id, platform, url, title, directory, branch?, status, origin, routineId?, parentId?, timeCreated, timeUpdated, archived, remoteId?}[], or (Session & {url})[] with detail"},
	{name: "search", description: "Searches all available session IDs, titles, directories, platforms, and host names before applying the result limit, including older and archived sessions. Accepts origin and exclude_origin with the same defaults as list, so plugin sessions are hidden unless origin names plugin. With content true, also searches user and assistant message text shown in the conversation (not tool output or hidden messages) of sessions updated in the last since_days; queries under 3 characters and very common phrases are slower.", example: `{"action":"search","query":"weave-cli","content":true,"since_days":7}`, required: []string{"query"}, optional: []string{"directory", "limit", "content", "since_days", "origin", "exclude_origin"}, output: "(Session & {url, matches?: {partId, messageId, role, snippet}[]})[]"},
	{name: "get", description: "Gets one session with its latest messages and parts, plus an optional creator reference (platform, sessionId, createdAt) identifying the launching session. Creator provenance is separate from native parentId and sessionTree. needs_user and pending report a permission or question the session is waiting on, as in wait. Without platform, every platform is searched.", example: `{"action":"get","session_id":"ocm_1","message_limit":20}`, required: []string{"session_id"}, optional: []string{"platform", "message_limit"}, output: "SessionDetail & {url, needs_user, pending?, pending_truncated?, pending_unknown?}"},
	{name: "send", description: "Sends prompt to an existing session immediately, including mid-turn, without waiting for its reply. session_id identifies the recipient, not the caller, by its Ocman session ID (ocm_…). Omit platform only when the recipient is unambiguous. Uses normal project/session model selection and the recipient's permissions; does not create a session or modify its held queue. With queue true, a recipient whose turn is running receives it when that turn ends instead, after messages already held; an idle recipient normally receives it right away.", example: `{"action":"send","session_id":"ocm_recipient","platform":"opencode","prompt":"The tests passed; continue with the review."}`, required: []string{"session_id", "prompt"}, optional: []string{"platform", "queue"}, output: "{platform, session_id, sent: true}, or {platform, session_id, sent, queued, message_id?} with queue"},
	queuedAction,
	cancelQueuedAction,
	{name: "archive", description: "Archives a session, hiding it from the sidebar, for example after its pull request merged. session_id identifies the target, which may be the calling session. An idle session is archived immediately. A busy session on this machine is archived when its current turn finishes (deferred: true), because activity after the archive time resurfaces it; this covers a session archiving itself. A deferred archive is held in memory and dropped if ocman restarts first. A busy session on a remote machine is rejected; retry after its turn finishes. Later activity, such as a new prompt, resurfaces an archived session.", example: `{"action":"archive","session_id":"ocm_1"}`, required: []string{"session_id"}, optional: []string{"platform"}, output: "{platform, session_id, archived, deferred?}"},
	{name: "unarchive", description: "Unarchives a session and cancels any pending deferred archive for it.", example: `{"action":"unarchive","session_id":"ocm_1"}`, required: []string{"session_id"}, optional: []string{"platform"}, output: "{platform, session_id, archived: false}"},
	{name: "create", description: "Starts a new top-level session and sends it prompt. Render the returned url as a clickable Markdown link for the user. OpenCode request metadata and managed Claude/Codex MCP configuration supply caller context automatically. Other clients supply their own platform and session_id, or explicit platform, model and absolute directory. When model is omitted, the caller's current model is inherited only if the catalog for the target platform and directory confirms it is available; otherwise project and platform defaults apply. An omitted directory uses the caller's project root. Explicit destination fields never remove the creator link. Omitted agent uses the configured default. Omitted worktree creates a fresh worktree when eligible, otherwise uses the current checkout; set worktree false to use the given directory.", example: `{"action":"create","prompt":"Review the open PR"}`, required: []string{"prompt"}, optional: []string{"model", "agent", "worktree", "title", "directory", "platform", "session_id"}, output: "{platform, session_id, directory, url}"},
}, append(superviseActions, upkeepActions...)...)

func sessionServerTools(tools *sessionTools) []server.ServerTool {
	if tools == nil || tools.svc == nil {
		return nil
	}
	return []server.ServerTool{{Tool: mcplib.NewTool("sessions",
		mcplib.WithDescription("Inspect, search, create, message, wait for, stop, compact, fork, archive, and snooze sessions (actions: help, list, search, get, create, send, queued, cancel_queued, wait, stop, archive, unarchive, compact, fork, snooze, unsnooze). When presenting sessions from list, search, get, create, or fork, use the returned url as a clickable Markdown link for the user. Use action help for schemas and examples."),
		mcplib.WithString("action", mcplib.Required()), mcplib.WithString("session_id"), mcplib.WithString("platform"),
		mcplib.WithString("directory"), mcplib.WithString("query"), mcplib.WithNumber("limit"), mcplib.WithNumber("message_limit"),
		mcplib.WithString("prompt"), mcplib.WithString("model", mcplib.Description("provider/model")), mcplib.WithString("agent"), mcplib.WithString("title"),
		mcplib.WithBoolean("worktree", mcplib.Description("Override automatic worktree selection; false uses the current checkout.")),
		queueArgument, messageIDArgument, untilArgument,
		mcplib.WithBoolean("content"), mcplib.WithNumber("since_days"), mcplib.WithNumber("timeout_seconds", mcplib.Description("wait: seconds to wait, 5-50 (default 25).")),
		mcplib.WithString("origin", mcplib.Description("list and search: comma-separated origins to include, e.g. user, routine, plugin or external. Naming plugin here is the only way to see plugin sessions.")),
		mcplib.WithString("exclude_origin", mcplib.Description("list and search: comma-separated origins to exclude, e.g. routine. Plugin sessions are always excluded unless origin is set.")),
		mcplib.WithBoolean("detail", mcplib.Description("list: return full session metadata instead of compact rows."))), Handler: tools.handle}}
}

func (t *sessionTools) handle(ctx context.Context, req mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
	action, err := req.RequireString("action")
	if err != nil {
		return mcplib.NewToolResultError("action is required"), nil
	}
	registered, ok := sessionActionFor(action)
	if !ok {
		return mcplib.NewToolResultError("unknown action"), nil
	}
	arguments, ok := req.Params.Arguments.(map[string]any)
	for _, field := range registered.required {
		if value, present := arguments[field]; !ok || !present || value == nil || value == "" {
			return mcplib.NewToolResultError(field + " is required"), nil
		}
	}

	switch action {
	case "help":
		return toolResultJSON(sessionHelp()), nil
	case "list", "search":
		limit := req.GetInt("limit", 100)
		if limit < 1 || limit > 500 {
			return mcplib.NewToolResultError("limit must be between 1 and 500"), nil
		}
		query := strings.TrimSpace(req.GetString("query", ""))
		if action == "search" && query == "" {
			return mcplib.NewToolResultError("query is required"), nil
		}
		sinceDays := req.GetInt("since_days", 7)
		if sinceDays < 1 || sinceDays > 365 {
			return mcplib.NewToolResultError("since_days must be between 1 and 365"), nil
		}
		var filter sessionListFilter
		if action == "list" {
			if filter, err = parseSessionListFilter(req); err != nil {
				return mcplib.NewToolResultError(err.Error()), nil
			}
		} else if filter.include, filter.exclude, err = parseSessionOriginFilter(req.GetArguments()); err != nil {
			return mcplib.NewToolResultError(err.Error()), nil
		}
		directory := req.GetString("directory", "")
		sessions, err := t.svc.ListSessions(ctx, directory)
		if err != nil {
			return mcplib.NewToolResultError("session request failed"), nil
		}
		// Origin filters apply before content search and the limit, so
		// excluded sessions neither match nor crowd out results.
		sessions = filter.apply(sessions)
		if action == "search" && req.GetBool("content", false) {
			since := time.Now().AddDate(0, 0, -sinceDays).UnixMilli()
			matches, err := t.svc.SearchSessionText(ctx, query, directory, since, sessions)
			if err != nil {
				return mcplib.NewToolResultError("session request failed"), nil
			}
			results := searchSessionsWithContent(sessions, query, matches)
			if len(results) > limit {
				results = results[:limit]
			}
			for i := range results {
				results[i].URL = t.sessionDashboardURL(results[i].ID, results[i].Platform)
			}
			return toolResultJSON(results), nil
		}
		if action == "search" {
			sessions = searchSessions(sessions, query)
		}
		if len(sessions) > limit {
			sessions = sessions[:limit]
		}
		if action == "list" && !filter.detail {
			return toolResultJSON(t.compactSessions(sessions)), nil
		}
		results := make([]sessionLookupResult, 0, len(sessions))
		for _, s := range sessions {
			results = append(results, sessionLookupResult{Session: s, URL: t.sessionDashboardURL(s.ID, s.Platform)})
		}
		return toolResultJSON(results), nil
	case "get":
		limit := req.GetInt("message_limit", 20)
		if limit < 0 || limit > 100 {
			return mcplib.NewToolResultError("message_limit must be between 0 and 100"), nil
		}
		detail, err := t.svc.GetSession(ctx, req.GetString("platform", ""), req.GetString("session_id", ""), limit)
		if errors.Is(err, platforms.ErrNotFound) {
			return mcplib.NewToolResultError("session not found"), nil
		}
		var ambiguous AmbiguousSessionError
		if errors.As(err, &ambiguous) {
			return mcplib.NewToolResultError(ambiguous.Error()), nil
		}
		if err != nil {
			return mcplib.NewToolResultError("session request failed"), nil
		}
		return toolResultJSON(struct {
			*platforms.SessionDetail
			*PendingPrompts
			URL string `json:"url"`
		}{detail, t.prompts(ctx, detail.Session.Platform, detail.Session.ID), t.sessionDashboardURL(detail.Session.ID, detail.Session.Platform)}), nil
	case "create":
		return t.create(ctx, req), nil
	case "send":
		return t.send(ctx, req), nil
	case "queued":
		return t.queued(ctx, req), nil
	case "cancel_queued":
		return t.cancelQueued(ctx, req), nil
	case "wait":
		return t.wait(ctx, req), nil
	case "stop":
		return t.stop(ctx, req), nil
	case "archive", "unarchive":
		return t.archive(ctx, req, action == "archive"), nil
	case "compact", "fork", "snooze", "unsnooze":
		return t.upkeep(ctx, req, action), nil
	}
	return mcplib.NewToolResultError("unknown action"), nil
}

func sessionActionFor(name string) (sessionAction, bool) {
	for _, action := range sessionActions {
		if action.name == name {
			return action, true
		}
	}
	return sessionAction{}, false
}

func sessionHelp() map[string]any {
	help := make(map[string]any, len(sessionActions)+3)
	actions := make([]string, 0, len(sessionActions))
	for _, action := range sessionActions {
		actions = append(actions, action.name)
		help[action.name] = map[string]any{"required": append([]string{}, action.required...), "optional": append([]string{}, action.optional...), "action": action.description, "example": action.example, "output_schema": action.output}
	}
	help["actions"] = actions
	help["rules"] = []string{"create, send, archive, and unarchive change state; use them only when the user requests session creation, messaging, or archiving", "list and search return at most 500 results; search matches the full available catalogue before applying this limit, including older and archived sessions; list applies since_days, and list and search apply origin filters before the limit; plugin sessions are excluded unless origin names plugin", "message_limit is between 0 and 100; 0 returns metadata without messages", "get and send: platform is optional; pass it when the session_id exists on multiple platforms", "send: session_id is the recipient; prompt is plain text; sends immediately without waiting for a reply or modifying the held queue, unless queue is true; do not blindly retry uncertain delivery failures", "create: model is provider/model; directory is absolute; platform selects the target platform and machine; session_id is optional and requires platform to identify the calling session", "create: the new session uses the platform's default permissions", "search content: opt-in; queries under 3 characters and very common phrases are slower; since_days is between 1 and 365 (default 7); only this machine's sessions are content-searched; at most 5 matches per session"}
	help["errors"] = []string{"action is required", "unknown action", "session not found", "session_id exists on multiple platforms (<platforms>); pass platform", "session request failed", "prompt is required", "model must be provider/model", "directory must be absolute", "session_id requires platform", "invalid session request: <reason>", "session <id> was created on <platform> but setup or prompt delivery failed", "since_days must be between 1 and 365", "<origin|exclude_origin> values must be <known origins>", "detail must be a boolean", "session_id is required", "platform must be a string", "session messaging is unavailable"}
	help["rules"] = append(help["rules"].([]string), "create: supply caller platform and session_id, or explicit platform, model, and directory; directory alone never inherits caller context")
	help["rules"] = append(help["rules"].([]string), "create: supplied caller identity is validated and saved as the new session's creator, including cross-project launches; this does not establish native subagent ancestry or inherit permissions")
	help["rules"] = append(help["rules"].([]string), "create: transport caller context is resolved automatically from the local catalogue without reading conversation history; destination platform/model/directory never replace it. Invalid, ambiguous or conflicting caller context stops creation; do not retry without caller context")
	help["rules"] = append(help["rules"].([]string), "create: when model is omitted, inherit the caller's model only if the target platform and directory catalog confirms it is available; otherwise use project and platform defaults")
	help["rules"] = append(help["rules"].([]string), "create: unknown platforms and unverified or unavailable explicit models stop creation; ask the user to clarify, never drop requested platform/model fields or substitute defaults", "create: prompt admission is not execution; verify the actual platform and an assistant message's model with get before claiming startup. If no assistant message exists, report startup as unverified; do not nudge or resend without user approval")
	help["errors"] = append(help["errors"].([]string), "create requires caller platform and session_id, or explicit platform, model, and directory", "session creation failed during <stage>: <cause>. <retry advice>", "session creation outcome is uncertain after <stage>: session <id> may exist. Do not create another session; ...")
	help["rules"] = append(help["rules"].([]string), "create failures name the failed stage and cause and say whether a retry can help; follow that advice instead of probing with changed arguments, and report non-retryable failures to the user")
	help["rules"] = append(help["rules"].([]string), "archive and unarchive: platform is optional as for get; the session's update time is resolved server-side", "archive: a busy session on this machine returns deferred true and is archived when its current turn finishes; a busy remote session is rejected")
	help["rules"] = append(help["rules"].([]string), "list and search include a url in each row; get returns a top-level url. Use the returned root-relative url as a clickable Markdown link when presenting a session to the user")
	help["errors"] = append(help["errors"].([]string), ErrArchiveBusyRemote.Error(), "session archiving is unavailable")
	help["rules"] = append(help["rules"].([]string), queueRules...)
	help["errors"] = append(help["errors"].([]string), queueErrors...)
	help["rules"] = append(help["rules"].([]string), superviseRules...)
	help["errors"] = append(help["errors"].([]string), superviseErrors...)
	help["rules"] = append(help["rules"].([]string), upkeepRules...)
	help["errors"] = append(help["errors"].([]string), upkeepErrors...)
	return help
}

func searchSessions(sessions []db.Session, query string) []db.Session {
	query = strings.ToLower(strings.TrimSpace(query))
	result := make([]db.Session, 0)
	for _, session := range sessions {
		if strings.Contains(strings.ToLower(strings.Join([]string{session.ID, session.Title, session.Directory, session.Platform, session.RemoteName}, "\n")), query) {
			result = append(result, session)
		}
	}
	return result
}

// searchSessionsWithContent keeps sessions that match on metadata or have
// content hits, in listing order, attaching up to maxMatchesPerSession hits.
// The catalogue must be untruncated so older content hits remain discoverable.
func searchSessionsWithContent(sessions []db.Session, query string, matches []db.TextMatch) []sessionLookupResult {
	byKey := map[string][]db.TextMatch{}
	for _, m := range matches {
		key := m.Platform + "\x00" + m.SessionID
		if len(byKey[key]) < maxMatchesPerSession {
			byKey[key] = append(byKey[key], m)
		}
	}
	metadata := map[string]bool{}
	for _, s := range searchSessions(sessions, query) {
		metadata[s.Platform+"\x00"+s.ID] = true
	}
	results := make([]sessionLookupResult, 0)
	for _, s := range sessions {
		key := s.Platform + "\x00" + s.ID
		if hits := byKey[key]; metadata[key] || len(hits) > 0 {
			results = append(results, sessionLookupResult{Session: s, Matches: hits})
		}
	}
	return results
}
