package acpexecution

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"slices"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	acpbackend "github.com/ocman/ocman/internal/platforms/acp/backend"
	"github.com/ocman/ocman/internal/platforms/provider"
)

// History reads the sessions an agent stored.
type History interface {
	platforms.HistoryReader
	SessionIdentityMetadata(ctx context.Context, id string) (*db.Session, error)
	// AgentSessions lists every stored session and where it runs.
	AgentSessions(ctx context.Context) ([]db.Session, error)
	Close() error
}

// Platform is an agent whose turns go through ACP. Ocman runs the sessions it
// started. A message continues any other.
type Platform struct {
	History
	*Runtime
	gate sessionGate
	// listsWithCLI means that AgentSessions runs the CLI.
	listsWithCLI bool
}

// NewPlatform runs an agent whose history also goes through ACP. It supplies
// history.Unlisted, unless the agent lists every session it has.
func NewPlatform(ctx context.Context, cfg Config, history acpexec.HistoryConfig) (*Platform, error) {
	history.PlatformID, history.Name = string(cfg.ID), cfg.Name
	if !history.ListedOnly {
		history.Unlisted = func() ([]acp.SessionInfo, error) { return startedSessions(string(cfg.ID), cfg.StateDir, cfg.Root) }
	}
	p, err := NewPlatformWithHistory(ctx, cfg, acpexec.NewHistoryReader(history))
	if err != nil {
		return nil, err
	}
	p.listsWithCLI = true
	return p, nil
}

// NewPlatformWithHistory runs an agent that has its own history reader. It
// supplies cfg.ClaimDirectory.
func NewPlatformWithHistory(ctx context.Context, cfg Config, history History) (*Platform, error) {
	p := &Platform{History: history}
	cfg.ClaimDirectory = p.claimDirectoryOf
	var err error
	if p.Runtime, err = New(ctx, cfg); err != nil {
		return nil, err
	}
	return p, nil
}

func (p *Platform) ID() platforms.ID    { return p.id }
func (p *Platform) DisplayName() string { return p.name }

// Available needs only the CLI: without tmux, history still imports.
func (p *Platform) Available(context.Context) bool {
	_, err := exec.LookPath(p.CLI)
	return err == nil
}

// Close detaches from the supervisor and stops the history process.
func (p *Platform) Close() {
	p.Runtime.Close()
	_ = p.History.Close()
}

// SessionIdentityMetadata prefers Ocman's own record: agents may not list a
// session before its first prompt.
func (p *Platform) SessionIdentityMetadata(ctx context.Context, id string) (*db.Session, error) {
	row, err := p.managedSession(id)
	if row != nil || err != nil {
		return row, err
	}
	return p.History.SessionIdentityMetadata(ctx, id)
}

func (p *Platform) SessionLifecycle(ctx context.Context, id string) (*platforms.SessionLifecycle, error) {
	life, err := p.LiveLifecycle(ctx, id)
	if err != nil {
		return nil, err
	}
	if life != nil {
		return life, p.addLatestMessage(ctx, id, life)
	}
	managed, err := p.Managed(id)
	if err != nil {
		return nil, err
	}
	writable, err := p.Writable(id)
	if err != nil {
		return nil, err
	}
	life = &platforms.SessionLifecycle{ReadOnly: !writable, External: !managed, Status: db.StatusDone}
	return life, p.addLatestMessage(ctx, id, life)
}

// latestMessage is the last message ingestion stored for a session. It is kept
// because asking the agent means opening the session, and a restarted
// supervisor does not know it.
type latestMessage struct {
	ID      string `json:"id"`
	Created int64  `json:"created"`
	Role    string `json:"role"`
}

func (p *Platform) latestMessageKey(id string) string {
	return string(p.id) + "-latest-message/" + id
}

func (p *Platform) addLatestMessage(ctx context.Context, id string, life *platforms.SessionLifecycle) error {
	if life.LatestMessageID != "" || life.External {
		return nil
	}
	value, ok, err := p.State.GetSetting(ctx, p.latestMessageKey(id))
	if err != nil || !ok {
		return err
	}
	var last latestMessage
	if err := json.Unmarshal([]byte(value), &last); err != nil {
		return fmt.Errorf("reading the latest %s message of %s: %w", p.name, id, err)
	}
	life.LatestMessageID, life.LatestMessageCreated, life.LatestMessageRole = last.ID, last.Created, last.Role
	return nil
}

func (p *Platform) saveLatestMessage(ctx context.Context, id string, messages []db.Message) error {
	if len(messages) == 0 {
		return nil
	}
	last := messages[len(messages)-1]
	var data db.MessageData
	if err := json.Unmarshal(last.Data, &data); err != nil {
		return err
	}
	value, err := json.Marshal(latestMessage{ID: last.ID, Created: last.TimeCreated, Role: data.Role})
	if err != nil {
		return err
	}
	return p.State.SetSetting(ctx, p.latestMessageKey(id), string(value))
}

// claimDirectoryOf is where the CLI started the session, from the agent's own list.
func (p *Platform) claimDirectoryOf(ctx context.Context, id string) (string, error) {
	row, err := p.History.SessionIdentityMetadata(ctx, id)
	if errors.Is(err, platforms.ErrNotFound) {
		return "", &platforms.UpstreamError{Status: http.StatusNotFound, Message: "this session no longer exists in " + p.name}
	}
	if err != nil {
		return "", err
	}
	return row.Directory, nil
}

func (p *Platform) HistoryCommitted(ctx context.Context, id string, snapshot *db.HistorySnapshot) error {
	if snapshot == nil {
		return nil
	}
	managed, err := p.Managed(id)
	if err != nil || !managed {
		return err
	}
	if err := p.saveLatestMessage(ctx, id, snapshot.Messages); err != nil {
		return err
	}
	return p.ConfirmHistory(ctx, id, snapshot)
}

// Hold makes other reads of and sends to a session wait until release.
func (p *Platform) Hold(ctx context.Context, id string) (release func(), err error) {
	return p.gate.acquire(ctx, id)
}

// HistorySnapshot and SendMessage take turns per session: each opens it in its
// own process, so a read would refuse a prompt sent meanwhile.
func (p *Platform) HistorySnapshot(ctx context.Context, id string) (*db.HistorySnapshot, error) {
	release, err := p.Hold(ctx, id)
	if err != nil {
		return nil, err
	}
	defer release()
	return p.History.HistorySnapshot(ctx, id)
}

func (p *Platform) SendMessage(ctx context.Context, req platforms.SendMessageRequest) error {
	release, err := p.Hold(ctx, req.SessionID)
	if err != nil {
		return err
	}
	defer release()
	return p.Runtime.SendMessage(ctx, req)
}

// managedSession is Ocman's record of a session it started or claimed, or nil.
func (p *Platform) managedSession(id string) (*db.Session, error) {
	if managed, err := p.Managed(id); err != nil || !managed {
		return nil, err
	}
	rows, err := acpbackend.ManagedSessions(string(p.id), p.StateDir, p.Root)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if row.ID == id {
			return &row, nil
		}
	}
	return nil, nil
}

// startedSessions describes the sessions Ocman recorded as an agent's list would,
// because agents leave a session out until its first prompt.
func startedSessions(id, stateDir, root string) ([]acp.SessionInfo, error) {
	rows, err := acpbackend.ManagedSessions(id, stateDir, root)
	if err != nil {
		return nil, err
	}
	infos := make([]acp.SessionInfo, 0, len(rows))
	for _, row := range rows {
		created := time.UnixMilli(row.TimeCreated).UTC().Format(time.RFC3339Nano)
		infos = append(infos, acp.SessionInfo{SessionId: acp.SessionId(row.ID), Cwd: row.Directory, UpdatedAt: &created})
	}
	return infos, nil
}

// WorktreeRuntimeSessions is a safety inventory: the sessions Ocman recorded,
// running ones first, then every other session the agent lists, because one that
// is open in the CLI cannot be imported. It starts no supervisor. Asking can start
// an agent process, which opens no session. An agent whose CLI is needed for that
// but not installed is skipped; any other that cannot answer is an error.
func (p *Platform) WorktreeRuntimeSessions(ctx context.Context) ([]db.Session, error) {
	rows, err := p.ManagedSessions(ctx)
	if err != nil {
		return nil, err
	}
	if !p.listsWithCLI || p.Available(ctx) {
		listed, err := p.AgentSessions(ctx)
		if err != nil {
			return nil, err
		}
		rows = append(rows, listed...)
	}
	seen := make(map[string]bool, len(rows))
	return slices.DeleteFunc(rows, func(row db.Session) bool {
		known := seen[row.ID]
		seen[row.ID] = true
		return known
	}), nil
}

func (p *Platform) WorktreeRuntimeLifecycle(ctx context.Context, id string) (db.SessionLifecycle, error) {
	// Ocman's own records answer for its sessions without asking the agent again.
	rows, err := p.ManagedSessions(ctx)
	if err != nil {
		return db.SessionLifecycle{}, err
	}
	is := func(row db.Session) bool { return row.ID == id }
	i := slices.IndexFunc(rows, is)
	if i < 0 {
		if rows, err = p.WorktreeRuntimeSessions(ctx); err != nil {
			return db.SessionLifecycle{}, err
		}
		if i = slices.IndexFunc(rows, is); i < 0 {
			return db.SessionLifecycle{}, platforms.ErrNotFound
		}
	}
	life, err := p.SessionLifecycle(ctx, id)
	if err != nil {
		return db.SessionLifecycle{}, err
	}
	out := db.SessionLifecycle{Directory: rows[i].Directory, Status: life.Status, LatestMessageID: life.LatestMessageID,
		LatestMessageCreated: life.LatestMessageCreated, LatestMessageRole: life.LatestMessageRole}
	return provider.MergeWorktreeRuntimeLifecycle(out, id, rows[i:i+1], string(p.id), false)
}
