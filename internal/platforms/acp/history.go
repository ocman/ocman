package acpexec

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

// ErrHistoryStart wraps errors that occur while starting or handshaking the
// read-only ACP history process, distinguishing startup failures from
// incomplete inventories or mid-session read errors.
var ErrHistoryStart = errors.New("starting ACP history reader")

const defaultHistoryIdleTimeout = 30 * time.Second

// maxListPages bounds paginated session/list traversal. Overridable in tests.
var maxListPages = 1000

var errListTooLong = errors.New("ACP session list exceeded page limit")

// HistoryConfig configures a reusable ACP-backed platforms.HistoryReader.
// It is driven by Ocman's periodic conversation importer so the UI always
// reads from Ocman's canonical database rather than spawning agent processes.
type HistoryConfig struct {
	PlatformID  string
	SourceKey   string
	Name        string
	Options     Options
	IdleTimeout time.Duration
	// Stamp optionally identifies a session's content when the agent's listed
	// UpdatedAt may change without it. Without a stamp, UpdatedAt is used.
	Stamp func(id string) (HistoryStamp, bool)
	// Prepare optionally runs once on each new agent process before it is
	// used, for example to select the agent's saved sign-in.
	Prepare func(context.Context, *Client) error
	// Busy optionally recognizes a load refused because another process has the
	// session open. That session is deferred without restarting the agent.
	Busy func(error) bool
	// Missing optionally recognizes a load refused because the session no longer
	// exists. The agent is not restarted.
	Missing func(error) bool
	// Include optionally selects the listed sessions to import; nil takes all.
	Include func(acp.SessionInfo) bool
	// ListedOnly marks an agent whose session/load creates a session it does not
	// have. A session absent from the list just before a load is not loaded, so
	// that reading a deleted one does not bring it back empty. One deleted
	// between the check and the load still can. Not for use with Unlisted.
	ListedOnly bool
	// Unlisted optionally returns sessions the agent may leave out of its list,
	// for example before their first prompt. The agent's own entry wins, and a
	// session found Missing is left out from then on. An error fails the
	// inventory, because a short one reads as deletions.
	Unlisted func() ([]acp.SessionInfo, error)
	// Origin optionally reads the message ID and time (Unix milliseconds) an
	// agent reports outside the standard fields. Zero values mean unknown.
	Origin func(acp.SessionNotification) (messageID string, created int64)
	// Check optionally refuses a session before it is loaded, for an agent
	// whose load does not refuse it. Busy and Missing recognize its errors.
	Check func(id string) error
	// End optionally recognizes the first update after the replayed history.
	End func(acp.SessionNotification) bool
}

// HistoryStamp replaces a listed session's UpdatedAt. Both fields must stay the
// same until the session's content changes.
type HistoryStamp struct {
	Version   string
	UpdatedAt int64 // Unix milliseconds; also dates the replayed messages
}

// HistoryReader imports external sessions from any ACP agent that supports
// session/list and session/load (with optional session/close).
type HistoryReader struct {
	cfg HistoryConfig

	opMu    sync.Mutex      // serializes ACP list/load operations
	missing map[string]bool // sessions the agent no longer has, guarded by opMu

	mu        sync.Mutex
	client    *Client
	idleTimer *time.Timer
	idleGen   uint64
	closed    bool
	loadingID acp.SessionId
	loader    *ReplayConverter
	sessions  map[string]acp.SessionInfo
}

var _ platforms.HistoryReader = (*HistoryReader)(nil)

// NewHistoryReader constructs a lazy, idle-reaped ACP history reader.
func NewHistoryReader(cfg HistoryConfig) *HistoryReader {
	if cfg.IdleTimeout <= 0 {
		cfg.IdleTimeout = defaultHistoryIdleTimeout
	}
	return &HistoryReader{
		cfg:      cfg,
		missing:  map[string]bool{},
		sessions: map[string]acp.SessionInfo{},
	}
}

func (r *HistoryReader) HistoryIdentity(context.Context) (platforms.HistoryIdentity, error) {
	return platforms.HistoryIdentity{
		Platform:  r.cfg.PlatformID,
		SourceKey: r.cfg.SourceKey,
		Name:      r.cfg.Name,
	}, nil
}

// Close stops any active ACP reader client and prevents new ones from starting.
func (r *HistoryReader) Close() error {
	r.mu.Lock()
	r.closed = true
	if r.idleTimer != nil {
		r.idleTimer.Stop()
		r.idleTimer = nil
	}
	c := r.client
	r.client = nil
	r.mu.Unlock()
	if c != nil {
		return c.Close()
	}
	return nil
}

func (r *HistoryReader) HistoryInventory(ctx context.Context) ([]db.HistoryEntry, error) {
	r.opMu.Lock()
	defer r.opMu.Unlock()
	c, err := r.ensureClient(ctx)
	if err != nil {
		return nil, unavailableError(err)
	}
	defer r.scheduleIdle()
	if !c.info.AgentCapabilities.LoadSession || c.info.AgentCapabilities.SessionCapabilities.List == nil {
		return nil, unavailableError(platforms.ErrUnsupported)
	}
	list, err := r.listSessionsLocked(ctx, c)
	if err != nil {
		return nil, unavailableError(err)
	}
	entries := make([]db.HistoryEntry, 0, len(list))
	for _, info := range list {
		entries = append(entries, db.HistoryEntry{
			ID:      string(info.SessionId),
			Version: r.stamp(info).Version,
		})
	}
	return entries, nil
}

func (r *HistoryReader) HistorySnapshot(ctx context.Context, id string) (*db.HistorySnapshot, error) {
	r.opMu.Lock()
	defer r.opMu.Unlock()
	c, err := r.ensureClient(ctx)
	if err != nil {
		return nil, unavailableError(err)
	}
	defer r.scheduleIdle()
	info, ok := r.cachedInfo(id)
	if !ok {
		if _, err := r.listSessionsLocked(ctx, c); err != nil {
			return nil, unavailableError(err)
		}
		info, ok = r.cachedInfo(id)
		if !ok {
			return nil, platforms.ErrNotFound
		}
	}
	if r.cfg.ListedOnly {
		switch current, err := c.ListedSession(ctx, info.SessionId, info.Cwd); {
		case errors.Is(err, ErrSessionNotListed):
			r.forget(id)
			return nil, platforms.ErrNotFound
		case err != nil:
			r.dropClient(c)
			return nil, unavailableError(err)
		default:
			info = current
		}
	}
	if !filepath.IsAbs(info.Cwd) {
		return nil, unavailableError(errors.New("ACP session cwd is not absolute"))
	}
	// Stamp before loading, so content written meanwhile is read again.
	stamp := r.stamp(info)
	conv := NewReplayConverter(id, stamp.UpdatedAt)
	if r.cfg.Check != nil {
		err = r.cfg.Check(id)
	}
	if err == nil {
		r.setLoader(acp.SessionId(id), conv)
		_, err = c.LoadSession(ctx, acp.LoadSessionRequest{
			SessionId:  acp.SessionId(id),
			Cwd:        info.Cwd,
			McpServers: []acp.McpServer{},
		})
		r.setLoader("", nil)
	}
	if err != nil {
		if r.cfg.Busy != nil && r.cfg.Busy(err) {
			return nil, fmt.Errorf("%w: ACP session is open in another process", db.ErrHistoryChanged)
		}
		if r.cfg.Missing != nil && r.cfg.Missing(err) {
			// Ingestion confirms the deletion with a new inventory, which must
			// not list the session again.
			r.missing[id] = true
			r.forget(id)
			return nil, platforms.ErrNotFound
		}
		r.dropClient(c)
		return nil, unavailableError(err)
	}
	if _, closeErr := c.CloseSession(ctx, acp.CloseSessionRequest{SessionId: acp.SessionId(id)}); closeErr != nil && !errors.Is(closeErr, platforms.ErrUnsupported) {
		// Best-effort release; a closed/errored transport will be restarted on next call.
		r.dropClient(c)
	}
	messages, parts, replayTitle, replayUpdated := conv.Build()
	session := sessionFromInfo(r.cfg.PlatformID, info)
	session.TimeCreated, session.TimeUpdated = stamp.UpdatedAt, stamp.UpdatedAt
	if replayTitle != "" && session.Title == "" {
		session.Title = replayTitle
	}
	if !stamp.stable && replayUpdated > session.TimeUpdated {
		session.TimeUpdated = replayUpdated
	}
	if len(messages) > 0 {
		session.TimeCreated = messages[0].TimeCreated
		if session.TimeUpdated == 0 {
			session.TimeUpdated = messages[len(messages)-1].TimeCreated
		}
	} else if session.TimeCreated == 0 {
		session.TimeCreated = session.TimeUpdated
	}
	return &db.HistorySnapshot{
		Session:            session,
		Messages:           messages,
		Parts:              parts,
		Partial:            len(messages) == 0,
		EstimatedCreatedAt: true,
		ProjectDirectory:   session.Directory,
		Version:            stamp.Version,
	}, nil
}

// SessionIdentityMetadata returns metadata for id from the cached or refreshed
// ACP session list.
func (r *HistoryReader) SessionIdentityMetadata(ctx context.Context, id string) (*db.Session, error) {
	r.opMu.Lock()
	defer r.opMu.Unlock()
	if info, ok := r.cachedInfo(id); ok {
		s := sessionFromInfo(r.cfg.PlatformID, info)
		return &s, nil
	}
	c, err := r.ensureClient(ctx)
	if err != nil {
		return nil, unavailableError(err)
	}
	defer r.scheduleIdle()
	if _, err := r.listSessionsLocked(ctx, c); err != nil {
		return nil, unavailableError(err)
	}
	info, ok := r.cachedInfo(id)
	if !ok {
		return nil, platforms.ErrNotFound
	}
	s := sessionFromInfo(r.cfg.PlatformID, info)
	return &s, nil
}

// AgentSessions lists the agent's sessions with a process of its own, so it
// neither waits for an import that is loading a session nor needs a sign-in.
func (r *HistoryReader) AgentSessions(ctx context.Context) ([]db.Session, error) {
	c, err := Start(ctx, r.cfg.Options, Handlers{Update: func(context.Context, acp.SessionNotification) error { return nil }})
	if err != nil {
		return nil, unavailableError(fmt.Errorf("%w: %w", ErrHistoryStart, err))
	}
	defer func() { _ = c.Close() }()
	list, err := listPages(ctx, c)
	if errors.Is(err, platforms.ErrUnsupported) && r.cfg.Prepare != nil {
		// Prepare knows why this agent offers no list, such as a missing sign-in.
		err = errors.Join(err, r.cfg.Prepare(ctx, c))
	}
	if err != nil {
		return nil, unavailableError(err)
	}
	rows := make([]db.Session, 0, len(list))
	for _, info := range r.included(list) {
		rows = append(rows, sessionFromInfo(r.cfg.PlatformID, info))
	}
	return rows, nil
}

// listPages follows every page of the agent's session list.
func listPages(ctx context.Context, c *Client) ([]acp.SessionInfo, error) {
	var all []acp.SessionInfo
	err := eachPage(ctx, c, nil, func(page []acp.SessionInfo) bool {
		all = append(all, page...)
		return true
	})
	return all, err
}

// eachPage passes the pages of the agent's session list to yield until it
// returns false. The list is of one directory if cwd is set.
func eachPage(ctx context.Context, c *Client, cwd *string, yield func([]acp.SessionInfo) bool) error {
	var cursor *string
	for page := 0; page < maxListPages; page++ {
		resp, err := c.ListSessions(ctx, acp.ListSessionsRequest{Cwd: cwd, Cursor: cursor})
		if err != nil {
			return err
		}
		if !yield(resp.Sessions) || resp.NextCursor == nil || *resp.NextCursor == "" {
			return nil
		}
		cursor = resp.NextCursor
	}
	return errListTooLong
}

// included drops the listed sessions that HistoryConfig.Include leaves out.
func (r *HistoryReader) included(list []acp.SessionInfo) []acp.SessionInfo {
	if r.cfg.Include == nil {
		return list
	}
	return slices.DeleteFunc(list, func(info acp.SessionInfo) bool { return !r.cfg.Include(info) })
}

func (r *HistoryReader) listSessionsLocked(ctx context.Context, c *Client) ([]acp.SessionInfo, error) {
	all, err := listPages(ctx, c)
	if err != nil {
		if !errors.Is(err, errListTooLong) {
			r.dropClient(c)
		}
		return nil, err
	}
	all = r.included(all)
	sessions := make(map[string]acp.SessionInfo, len(all))
	for _, info := range all {
		sessions[string(info.SessionId)] = info
	}
	if r.cfg.Unlisted != nil {
		// Read after the agent's list, so a session that it lists
		// meanwhile is in one of the two.
		unlisted, err := r.cfg.Unlisted()
		if err != nil {
			return nil, fmt.Errorf("reading sessions the agent does not list: %w", err)
		}
		for _, info := range unlisted {
			id := string(info.SessionId)
			if _, listed := sessions[id]; !listed && !r.missing[id] {
				sessions[id] = info
				all = append(all, info)
			}
		}
	}
	r.mu.Lock()
	r.sessions = sessions
	r.mu.Unlock()
	return all, nil
}

func (r *HistoryReader) cachedInfo(id string) (acp.SessionInfo, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	info, ok := r.sessions[id]
	return info, ok
}

func (r *HistoryReader) forget(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.sessions, id)
}

func (r *HistoryReader) setLoader(id acp.SessionId, conv *ReplayConverter) {
	r.mu.Lock()
	r.loadingID = id
	r.loader = conv
	r.mu.Unlock()
}

func (r *HistoryReader) handleUpdate(_ context.Context, p acp.SessionNotification) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.loader != nil && p.SessionId == r.loadingID {
		if r.cfg.Origin != nil {
			r.loader.SetOrigin(r.cfg.Origin(p))
		}
		if r.cfg.End != nil && r.cfg.End(p) {
			r.loader.End()
		}
		r.loader.Apply(p.Update)
	}
	return nil
}

func (r *HistoryReader) ensureClient(ctx context.Context) (*Client, error) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil, context.Canceled
	}
	if r.idleTimer != nil {
		r.idleTimer.Stop()
		r.idleTimer = nil
	}
	r.idleGen++
	c := r.client
	r.mu.Unlock()
	if c != nil {
		select {
		case <-c.Done():
			r.dropClient(c)
		default:
			return c, nil
		}
	}
	c, err := Start(ctx, r.cfg.Options, Handlers{Update: r.handleUpdate})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrHistoryStart, err)
	}
	if r.cfg.Prepare != nil {
		if err := r.cfg.Prepare(ctx, c); err != nil {
			_ = c.Close()
			return nil, fmt.Errorf("%w: %w", ErrHistoryStart, err)
		}
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		_ = c.Close()
		return nil, context.Canceled
	}
	r.client = c
	r.mu.Unlock()
	return c, nil
}

func (r *HistoryReader) dropClient(c *Client) {
	r.mu.Lock()
	if r.client == c {
		r.client = nil
	}
	r.mu.Unlock()
	_ = c.Close()
}

func (r *HistoryReader) scheduleIdle() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.client == nil {
		return
	}
	if r.idleTimer != nil {
		r.idleTimer.Stop()
	}
	r.idleGen++
	gen := r.idleGen
	r.idleTimer = time.AfterFunc(r.cfg.IdleTimeout, func() { r.reapIdle(gen) })
}

func (r *HistoryReader) reapIdle(gen uint64) {
	if !r.opMu.TryLock() {
		return
	}
	defer r.opMu.Unlock()
	r.mu.Lock()
	if r.idleGen != gen {
		r.mu.Unlock()
		return
	}
	c := r.client
	r.client = nil
	r.idleTimer = nil
	r.mu.Unlock()
	if c != nil {
		_ = c.Close()
	}
}

func unavailableError(err error) error {
	if errors.Is(err, db.ErrHistoryChanged) || errors.Is(err, platforms.ErrNotFound) {
		return err
	}
	return fmt.Errorf("%w: %w", platforms.ErrHistoryUnavailable, err)
}

func sessionFromInfo(platformID string, info acp.SessionInfo) db.Session {
	updated := sessionUpdatedAt(info)
	return db.Session{
		ID:          string(info.SessionId),
		Platform:    platformID,
		Title:       derefString(info.Title),
		Directory:   filepath.Clean(info.Cwd),
		TimeCreated: updated,
		TimeUpdated: updated,
	}
}

func sessionUpdatedAt(info acp.SessionInfo) int64 {
	if info.UpdatedAt == nil {
		return 0
	}
	if ts, ok := parseACPTime(*info.UpdatedAt); ok {
		return ts
	}
	return 0
}

type sessionStamp struct {
	HistoryStamp
	stable bool // from HistoryConfig.Stamp, not the agent's UpdatedAt
}

// stamp is the only source of versions, so inventory and snapshot agree.
func (r *HistoryReader) stamp(info acp.SessionInfo) sessionStamp {
	s := sessionStamp{HistoryStamp: HistoryStamp{Version: derefString(info.UpdatedAt), UpdatedAt: sessionUpdatedAt(info)}}
	if r.cfg.Stamp != nil {
		if stable, ok := r.cfg.Stamp(string(info.SessionId)); ok {
			s = sessionStamp{HistoryStamp: stable, stable: true}
		}
	}
	s.Version = fmt.Sprintf("acp:%q:%q:%q", s.Version, derefString(info.Title), info.Cwd)
	return s
}
