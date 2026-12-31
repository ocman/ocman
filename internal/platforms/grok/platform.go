// Package grok runs an installed Grok CLI over ACP and imports its sessions. It
// always uses the user's own Grok configuration and sign-in.
package grok

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	acpexecution "github.com/ocman/ocman/internal/platforms/acp/execution"
	"github.com/ocman/ocman/internal/state"
	log "github.com/sirupsen/logrus"
)

const ID = "grok"

// supervisorIdentity replaces older supervisors; see acpexecution.Config.
const supervisorIdentity = "2" // 2 claims sessions

// Platform reads history over ACP, because Grok's own files are undocumented.
// Ocman runs the sessions it started. A message continues any other.
type Platform struct {
	*acpexec.HistoryReader
	*acpexecution.Runtime
	catalog *modelCatalog
	gate    sessionGate
}

var (
	_ platforms.Integration                = (*Platform)(nil)
	_ platforms.HistoryReader              = (*Platform)(nil)
	_ platforms.HistoryCommitObserver      = (*Platform)(nil)
	_ platforms.SessionIdentityProbe       = (*Platform)(nil)
	_ platforms.LifecycleReader            = (*Platform)(nil)
	_ platforms.SessionAccessReader        = (*Platform)(nil)
	_ platforms.LiveDirectoryCatalogReader = (*Platform)(nil)
	_ platforms.CachedSessionObserver      = (*Platform)(nil)
	_ platforms.CachedSessionAvailability  = (*Platform)(nil)
	_ platforms.ReloadIdleReader           = (*Platform)(nil)
	_ platforms.ConnectionInspector        = (*Platform)(nil)
	_ platforms.ModelCatalogRefresher      = (*Platform)(nil)
	_ platforms.WorktreeRuntimeReader      = (*Platform)(nil)
)

type Config struct {
	// Root is the Grok home, which must be the one the user's own CLI uses.
	Root, DataDir, Version string
	Skills                 map[string][]byte // added to the Grok home
	State                  *state.DB
	WaitForMCP             bool // server publishes the final listener outcome via SetMCPAddr
}

// DefaultHome is the directory the Grok CLI itself would use.
func DefaultHome() string {
	if home := os.Getenv("GROK_HOME"); home != "" {
		return home
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".grok")
}

func NewManaged(ctx context.Context, cfg Config) (*Platform, error) {
	cli := "grok"
	if path, err := exec.LookPath(cli); err == nil {
		cli = path
	}
	return newPlatform(ctx, cfg, cli, acpexec.Options{Command: launchCommand(cli), Version: cfg.Version, Env: childEnv(filepath.Clean(cfg.Root))})
}

func newPlatform(ctx context.Context, cfg Config, cli string, history acpexec.Options) (*Platform, error) {
	if cfg.State == nil || !filepath.IsAbs(cfg.DataDir) || !filepath.IsAbs(cfg.Root) {
		return nil, errors.New("owner state and absolute Grok home and Ocman data directories are required for Grok")
	}
	home, stateDir := filepath.Clean(cfg.Root), filepath.Join(cfg.DataDir, ID)
	// The home is the user's own, so Ocman never creates it.
	root, err := filepath.EvalSymlinks(home)
	if err != nil {
		return nil, fmt.Errorf("opening the Grok home (run Grok once to create it): %w", err)
	}
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return nil, fmt.Errorf("preparing Grok state: %w", err)
	}
	if err := acpexec.SyncSkills(root, cfg.Skills); err != nil {
		log.WithError(err).Warn("installing Grok skills")
	}
	p := &Platform{catalog: newModelCatalog(home), HistoryReader: acpexec.NewHistoryReader(acpexec.HistoryConfig{
		PlatformID: ID,
		SourceKey:  home,
		Name:       platforms.DisplayName(ID),
		Options:    history,
		Prepare:    signIn,
		Busy:       heldElsewhere,
		Missing:    notFound,
		Origin:     origin,
		Unlisted:   func() ([]acp.SessionInfo, error) { return startedSessions(stateDir, root) },
	})}
	p.Runtime, err = acpexecution.New(ctx, acpexecution.Config{
		ID: ID, Name: platforms.DisplayName(ID), Identity: supervisorIdentity, CLI: cli, Root: root,
		StateDir: stateDir, DataDir: cfg.DataDir, Catalog: p.catalog, State: cfg.State, WaitForMCP: cfg.WaitForMCP,
		ClaimDirectory: p.claimDirectory,
		Args:           func(cli string) []string { return providerCommand().Args(cli, home, stateDir) },
	})
	if err != nil {
		return nil, err
	}
	return p, nil
}

func (*Platform) ID() platforms.ID    { return ID }
func (*Platform) DisplayName() string { return platforms.DisplayName(ID) }

// Available needs only the CLI: without tmux, history still imports.
func (p *Platform) Available(context.Context) bool {
	_, err := exec.LookPath(p.CLI)
	return err == nil
}

// Close detaches from the supervisor and stops the history process.
func (p *Platform) Close() {
	p.Runtime.Close()
	_ = p.HistoryReader.Close()
}

// SessionIdentityMetadata prefers Ocman's own record: Grok does not list a
// session before its first prompt.
func (p *Platform) SessionIdentityMetadata(ctx context.Context, id string) (*db.Session, error) {
	row, err := p.managedSession(id)
	if row != nil || err != nil {
		return row, err
	}
	return p.HistoryReader.SessionIdentityMetadata(ctx, id)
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
// because asking Grok means opening the session, and a restarted supervisor
// does not know it.
type latestMessage struct {
	ID      string `json:"id"`
	Created int64  `json:"created"`
	Role    string `json:"role"`
}

func latestMessageKey(id string) string { return "grok-latest-message/" + id }

func (p *Platform) addLatestMessage(ctx context.Context, id string, life *platforms.SessionLifecycle) error {
	if life.LatestMessageID != "" || life.External {
		return nil
	}
	value, ok, err := p.State.GetSetting(ctx, latestMessageKey(id))
	if err != nil || !ok {
		return err
	}
	var last latestMessage
	if err := json.Unmarshal([]byte(value), &last); err != nil {
		return fmt.Errorf("reading the latest Grok message of %s: %w", id, err)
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
	return p.State.SetSetting(ctx, latestMessageKey(id), string(value))
}

// claimDirectory is where the CLI started the session, from Grok's own list.
func (p *Platform) claimDirectory(ctx context.Context, id string) (string, error) {
	row, err := p.HistoryReader.SessionIdentityMetadata(ctx, id)
	if errors.Is(err, platforms.ErrNotFound) {
		return "", &platforms.UpstreamError{Status: http.StatusNotFound, Message: "this session no longer exists in Grok"}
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

// HistorySnapshot and SendMessage take turns per session: Grok lets one
// process open a session, so a read would refuse a prompt sent meanwhile.
func (p *Platform) HistorySnapshot(ctx context.Context, id string) (*db.HistorySnapshot, error) {
	release, err := p.gate.acquire(ctx, id)
	if err != nil {
		return nil, err
	}
	defer release()
	return p.HistoryReader.HistorySnapshot(ctx, id)
}

func (p *Platform) SendMessage(ctx context.Context, req platforms.SendMessageRequest) error {
	release, err := p.gate.acquire(ctx, req.SessionID)
	if err != nil {
		return err
	}
	defer release()
	return p.Runtime.SendMessage(ctx, req)
}
