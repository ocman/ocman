package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/ocman/ocman/internal/convstream"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessionhandoff"
	"github.com/ocman/ocman/internal/srvtiming"
	"github.com/ocman/ocman/internal/state"
	log "github.com/sirupsen/logrus"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// --- Sessions aggregation ---

// handleSessions fans out to every registered Platform adapter for
// session data, then applies local state (archived / seen).
func (s *Server) handleSessions(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("view") == "sidebar" || r.URL.Query().Get("view") == "running-count" {
		s.handleSidebarSessions(w, r)
		return
	}
	dir := r.URL.Query().Get("dir")
	since := httpx.QueryInt[int64](r, "since", 0)
	limit := httpx.QueryInt(r, "limit", 500)
	if limit < 0 {
		limit = 500
	}

	ctx := r.Context()
	// Concurrent, non-blocking fan-out across local + remote adapters.
	// Remote adapters are bounded by a short timeout so a slow/offline
	// remote never delays the unified list (FR-15, NFR-1).
	fanPhase := srvtiming.Begin(ctx, "sessions_fanout")
	all := s.fanOutSessions(ctx, dir, since, s.registry.RememberSessions)
	fanPhase.End()
	// Force-include pinned and snoozed sessions outside the time window.
	// These sets are typically small; each miss is a single
	// adapter lookup. Silently skip sessions that are deleted or
	// inaccessible.
	preserved, _ := s.stateDB.PinnedSessions(ctx)
	if preserved == nil {
		preserved = make(map[state.Key]int64)
	}
	snoozed, _ := s.stateDB.SnoozedSessions(ctx)
	for key, until := range snoozed {
		preserved[key] = until
	}
	if len(preserved) > 0 {
		have := make(map[state.Key]bool, len(all))
		for _, sess := range all {
			have[state.Key{Platform: s.sessionStatePlatform(sess.Platform), SessionID: sess.ID}] = true
		}
		for key := range preserved {
			if have[key] {
				continue
			}
			route, proven := s.publicSessionPlatform(key.Platform, key.SessionID)
			adapter, ok := s.registry.Get(platforms.ID(route))
			if !proven || !ok || !adapter.Available(ctx) {
				continue
			}
			row, err := platforms.ReadSessionSummary(ctx, adapter, key.SessionID)
			if err != nil || row == nil {
				continue
			}
			if dir != "" && row.Directory != dir {
				continue
			}
			row.Platform = route
			all = append(all, *row)
		}
	}

	// Sort all platforms together by recency, then apply the limit.
	// Project sidebars request limit=0 to keep every session in the time window.
	if limit == 0 {
		limit = len(all)
	}
	all, projectErr := s.handoffModule().Project(ctx, all)
	if projectErr != nil {
		httpx.ServerError(w, "projecting session bindings", projectErr)
		return
	}
	all = sortAndLimitSessions(all, limit)

	statePhase := srvtiming.Begin(ctx, "state_overlay")
	err := s.applySessionState(ctx, all)
	statePhase.EndWithDesc("applySessionState")
	if err != nil {
		httpx.ServerError(w, "fetching session state", err)
		return
	}

	// Enrich errored sessions with normalized notices (e.g. rate-limit
	// backoff) so the frontend can surface the reason without
	// platform-specific parsing.
	applySessionNotice(all)
	for i := range all {
		s.applyFallNotice(all[i].Platform, &all[i])
	}

	// Note: git status info is no longer attached here. The
	// /api/sessions handler used to fan out up to 8 concurrent
	// `git status` subprocesses per request, which produced
	// fork-pressure pauses on macOS (multi-second hiccups across
	// unrelated handlers; see docs/other/profiling.md). Components that
	// need per-directory git state now request /api/git/info
	// explicitly while they're mounted, so subprocess work is
	// scoped to "the user is actually looking at this directory"
	// rather than "every dashboard poll, every 5 seconds".

	if all == nil {
		all = []db.Session{} // [] not null: the frontend maps over it
	}
	httpx.WriteJSON(w, all)
}

func (s *Server) sessionPlatformID(adapter platforms.Platform) platforms.ID {
	if key, ok := s.registry.KeyFor(adapter); ok {
		return key
	}
	return adapter.ID()
}

func (s *Server) writeSessionPlatformError(w http.ResponseWriter, operation string, err error, adapter platforms.Platform, sessionID string) {
	httpx.WriteSessionPlatformError(w, operation, err, s.sessionPlatformID(adapter), adapter.DisplayName(), sessionID)
}

// --- Session detail ---

func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")

	limit := httpx.QueryInt(r, "limit", 30)
	offset := httpx.QueryInt(r, "offset", 0)

	adapter := s.resolvePlatformForSession(w, r, sessionID)
	if adapter == nil {
		return
	}

	// History trails the live stream: compose what this hub streamed but
	// history has not stored yet. The read begins before history is queried,
	// so a read that started later cannot release content from this one.
	// Clients replay only events after the cursor and page older history
	// without counting the composed messages.
	read := s.convStreamModule().Hub().BeginRead(convstream.Key{Platform: string(adapter.ID()), SessionID: sessionID})
	defer read.End()
	detail, err := adapter.Session(r.Context(), sessionID, limit, offset)
	if err != nil {
		s.writeSessionPlatformError(w, "fetching session", err, adapter, sessionID)
		return
	}
	remote := isRemotePlatformID(string(adapter.ID()))
	storedTotal := detail.TotalMessages
	composed := read.Compose(detail, limit, offset)
	s.conversationReadHeader(w, adapter, detail)
	s.enrichSessionDetail(r.Context(), string(adapter.ID()), sessionID, detail, !remote)
	routeKey := adapter.ID()
	if key, ok := s.registry.KeyFor(adapter); ok {
		routeKey = key
	}
	s.enrichTurnFailureHistory(r.Context(), string(routeKey), sessionID, detail)
	s.enrichSessionCreator(r.Context(), string(routeKey), sessionID, detail)
	if detail.Session != nil {
		detail.Session.ProjectDefaultModel = s.projectDefaultModel(r.Context(), detail.Session.Directory)
		if s.stateDB == nil {
			detail.Session.FactoryAttemptID, err = s.factoryAttemptID(r.Context(), string(routeKey), sessionID, detail.Session.ParentID)
			if err != nil {
				httpx.ServerError(w, "fetching Factory session tag", err)
				return
			}
		}
	}

	// Browsing preserves archive/snooze state. Use the same overlay and
	// activity-based resurface policy as the sidebar for local and remote rows.
	if s.stateDB != nil && detail.Session != nil {
		row := *detail.Session
		row.Platform = string(routeKey)
		if err := s.applySingleSessionState(r.Context(), &row); err != nil {
			httpx.ServerError(w, "applying session state", err)
			return
		}
		detail.Session.Archived = row.Archived
		detail.Session.SnoozedUntil = row.SnoozedUntil
		detail.Session.Seen = row.Seen
		detail.Session.SeenTimeUpdated = row.SeenTimeUpdated
		detail.Session.RoutineID = row.RoutineID
		detail.Session.FactoryAttemptID = row.FactoryAttemptID
		detail.Session.BackgroundTaskCount = row.BackgroundTaskCount
	}

	if key, ok := s.registry.KeyFor(adapter); ok {
		if detail.Session != nil {
			detail.Session.Platform = string(key)
		}
		for i := range detail.SessionTree {
			detail.SessionTree[i].Platform = string(key)
		}
	}
	if s.stateDB != nil && len(detail.SessionTree) > 0 {
		// Relatives carry the same read and archive state as in the session list.
		conversations, err := s.committedStateKeys(r.Context(), detail.SessionTree)
		if err == nil {
			err = s.applyUserFlags(r.Context(), detail.SessionTree, conversations, nil, false)
		}
		if err != nil {
			httpx.ServerError(w, "applying session tree state", err)
			return
		}
	}
	if a := sessionhandoff.Current(r.Context()); a.Root != "" {
		if err := s.handoffModule().MergeComposed(r.Context(), a, detail, limit, offset, storedTotal); err != nil {
			const op = "reading earlier platforms"
			var segmentErr *sessionhandoff.SegmentReadError
			if errors.As(err, &segmentErr) {
				var name string
				if earlier, ok := s.registry.Get(segmentErr.Platform); ok {
					name = earlier.DisplayName()
				} else {
					_, kind := platforms.SplitPlatformID(string(segmentErr.Platform))
					name = platforms.DisplayName(platforms.ID(kind))
				}
				httpx.WriteSessionPlatformError(w, op, err, segmentErr.Platform, name, segmentErr.SessionID)
			} else {
				httpx.WritePlatformError(w, op, err)
			}
			return
		}
	} else if err := s.handoffModule().ProjectDetail(r.Context(), detail); err != nil {
		httpx.ServerError(w, "projecting session bindings", err)
		return
	}
	body := map[string]interface{}{
		"session":           detail.Session,
		"sessionTree":       detail.SessionTree,
		"messages":          detail.Messages,
		"parts":             detail.Parts,
		"totalMessages":     detail.TotalMessages,
		"contextTokenCount": detail.ContextTokenCount,
		"defaultAgent":      detail.DefaultAgent,
		"defaultModel":      detail.DefaultModel,
	}
	if detail.HistoryRetryOffset != nil {
		body["historyRetryOffset"] = *detail.HistoryRetryOffset
	}
	if detail.ReportedUsage != nil {
		body["reportedUsage"] = detail.ReportedUsage
	}
	if detail.Creator != nil {
		body["creator"] = detail.Creator
	}
	if composed.Cursor != "" || len(composed.MessageIDs) > 0 {
		body["stream"] = map[string]any{"cursor": composed.Cursor, "composedMessageIds": composed.MessageIDs}
	}
	httpx.WriteJSON(w, body)
}

func (s *Server) enrichSessionDetail(ctx context.Context, platform, sessionID string, detail *platforms.SessionDetail, approvals bool) {
	// `nil` slices would marshal as `null`; the frontend expects `[]`.
	if detail.Messages == nil {
		detail.Messages = []db.Message{}
	}
	if detail.Parts == nil {
		detail.Parts = []db.Part{}
	}
	if detail.Session != nil {
		detail.Session.Notice = deriveSessionNotice(*detail.Session)
		s.applyFallNotice(platform, detail.Session)
	}
	if approvals && s.stateDB != nil {
		// Remote details are enriched on their owner before crossing gRPC;
		// the hub must not read its own state DB for a remote session.
		injectApprovalNotices(ctx, platform, sessionID, s.stateDB, &detail.Messages, &detail.Parts)
		s.enrichInterruptionHistory(ctx, platform, sessionID, detail)
	}
}

// EnrichRemoteSessionDetail applies state owned by this instance before a
// Session RPC returns the detail to its hub.
func (s *Server) EnrichRemoteSessionDetail(ctx context.Context, platform, sessionID string, detail *platforms.SessionDetail) {
	s.enrichSessionDetail(ctx, platform, sessionID, detail, true)
	s.enrichTurnFailureHistory(ctx, platform, sessionID, detail)
	detail.OwnerHistoryAt = time.Now().UnixMilli()
}

// handleSessionTasks returns sub-session data for a batch of task
// sessions. The frontend uses this to render embedded thread previews
// inside Task tool cards and to show live streaming output while a
// subagent is still running.
//
// Query params:
//   - ids: comma-separated list of task session IDs.
//   - limit: max messages per sub-session (default 10, max 30).
//
// Response: { "tasks": {...} }
func (s *Server) handleSessionTasks(w http.ResponseWriter, r *http.Request) {
	idsParam := r.URL.Query().Get("ids")
	var ids []string
	if idsParam != "" {
		ids = strings.Split(idsParam, ",")
	}
	const maxBatch = 20
	if len(ids) > maxBatch {
		ids = ids[:maxBatch]
	}

	limit := httpx.QueryInt(r, "limit", 10)
	if limit < 1 {
		limit = 1
	}
	if limit > 30 {
		limit = 30
	}

	type taskData struct {
		Platform string           `json:"platform"`
		Status   db.SessionStatus `json:"status,omitempty"`
		Messages json.RawMessage  `json:"messages"`
		Parts    json.RawMessage  `json:"parts"`
	}
	type taskWork struct {
		idx       int
		taskID    string
		sessionID string
		adapter   platforms.Platform
	}
	type taskOutcome struct {
		taskID      string
		data        taskData
		ok          bool
		identityErr error
		historyErr  error
		historyTask taskWork
	}
	queryPlatform := r.URL.Query().Get("platform")
	outcomes := make([]taskOutcome, len(ids))
	work := make([]taskWork, 0, len(ids))
	for i, rawID := range ids {
		taskID := strings.TrimSpace(rawID)
		if taskID == "" {
			continue
		}

		sessionID, platform := taskID, queryPlatform
		if strings.HasPrefix(taskID, "ocm_") || s.sessions.CanonicalSessionReferences(platform) {
			identity, err := s.sessions.LookupSessionReference(r.Context(), platform, taskID)
			if err != nil {
				outcomes[i].identityErr = err
				break
			}
			sessionID, platform = s.sessions.CoreSessionReference(identity), identity.Platform
			_, kind := platforms.SplitPlatformID(identity.Platform)
			if _, key, ok := s.registry.PlatformForCanonicalSource(r.Context(), identity.OwnerID, kind, identity.SourceKey); ok {
				platform = string(key)
			}
		}
		var adapter platforms.Platform
		var ok bool
		if platform != "" {
			adapter, ok = s.registry.Get(platforms.ID(platform))
			if !ok {
				outcomes[i].identityErr = platforms.ErrPlatformUnreachable
				break
			}
		} else {
			adapter, ok = s.registry.PlatformForSession(r.Context(), sessionID)
		}
		if !ok {
			continue
		}
		work = append(work, taskWork{idx: i, taskID: taskID, sessionID: sessionID, adapter: adapter})
	}

	taskCtxs := make([]context.Context, len(ids))
	taskCancels := make([]context.CancelFunc, len(ids))
	settled := make([]bool, len(ids))
	for i := range settled {
		settled[i] = true
	}
	for _, item := range work {
		settled[item.idx] = false
		taskCtxs[item.idx], taskCancels[item.idx] = context.WithCancel(r.Context())
	}
	defer func() {
		for _, cancel := range taskCancels {
			if cancel != nil {
				cancel()
			}
		}
	}()

	type indexedOutcome struct {
		idx     int
		outcome taskOutcome
	}
	// Buffer all launched workers so returning early on a settled fatal prefix
	// never blocks or leaks later workers that cannot exit immediately on cancel.
	done := make(chan indexedOutcome, len(work))
	for _, item := range work {
		go func(item taskWork) {
			var out taskOutcome
			defer func() { done <- indexedOutcome{idx: item.idx, outcome: out} }()

			ctx := taskCtxs[item.idx]
			detail, err := item.adapter.Session(ctx, item.sessionID, limit, 0)
			if err != nil {
				switch {
				case errors.Is(err, platforms.ErrHistoryUnavailable):
					out.historyErr = err
					out.historyTask = item
				case ctx.Err() != nil, errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded), status.Code(err) == codes.Canceled,
					errors.Is(err, platforms.ErrNotFound), errors.Is(err, platforms.ErrUnsupported),
					errors.Is(err, platforms.ErrPlatformUnreachable), errors.Is(err, platforms.ErrRemoteOffline):
				default:
					log.WithError(err).WithFields(log.Fields{
						"platform": s.sessionPlatformID(item.adapter), "platform_name": item.adapter.DisplayName(), "session_id": item.sessionID,
					}).Warn("fetching stored task conversation")
				}
				return
			}

			msgs := detail.Messages
			if msgs == nil {
				msgs = []db.Message{}
			}
			pts := detail.Parts
			if pts == nil {
				pts = []db.Part{}
			}

			msgsJSON, err := json.Marshal(msgs)
			if err != nil {
				return
			}
			ptsJSON, err := json.Marshal(pts)
			if err != nil {
				return
			}

			var status db.SessionStatus
			if detail.Session != nil {
				status = detail.Session.Status
			}
			routeKey := s.sessionPlatformID(item.adapter)
			out = taskOutcome{
				taskID: item.taskID,
				data:   taskData{Platform: string(routeKey), Status: status, Messages: msgsJSON, Parts: ptsJSON},
				ok:     true,
			}
		}(item)
	}

	writeFatalPrefix := func() bool {
		for i, out := range outcomes {
			if !settled[i] {
				return false
			}
			if out.identityErr != nil {
				writeIdentityError(w, out.identityErr)
				return true
			}
			if out.historyErr != nil {
				s.writeSessionPlatformError(w, "fetching stored task conversation", out.historyErr, out.historyTask.adapter, out.historyTask.sessionID)
				return true
			}
		}
		return false
	}

	if writeFatalPrefix() {
		return
	}
	for remaining := len(work); remaining > 0; remaining-- {
		ev := <-done
		outcomes[ev.idx] = ev.outcome
		settled[ev.idx] = true
		if ev.outcome.historyErr != nil {
			// Cancel only later tasks that cannot affect request-order
			// precedence; earlier tasks still finish normally.
			for j := ev.idx + 1; j < len(taskCancels); j++ {
				if taskCancels[j] != nil {
					taskCancels[j]()
				}
			}
		}
		if writeFatalPrefix() {
			return
		}
	}

	result := make(map[string]taskData, len(outcomes))
	for _, out := range outcomes {
		if out.ok {
			result[out.taskID] = out.data
		}
	}

	httpx.WriteJSON(w, map[string]interface{}{"tasks": result})
}
