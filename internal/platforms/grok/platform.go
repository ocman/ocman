// Package grok imports the sessions of an installed Grok CLI as read-only
// history. It always uses the user's own Grok configuration and sign-in.
package grok

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
)

const ID = "grok"

// Platform reads history over ACP, because Grok's own files are undocumented.
// It cannot run sessions, so every method that would is unsupported.
type Platform struct {
	*acpexec.HistoryReader
	cli string
}

var (
	_ platforms.Integration          = (*Platform)(nil)
	_ platforms.HistoryReader        = (*Platform)(nil)
	_ platforms.SessionIdentityProbe = (*Platform)(nil)
	_ platforms.LifecycleReader      = (*Platform)(nil)
	_ platforms.SessionAccessReader  = (*Platform)(nil)
	_ platforms.ConnectionInspector  = (*Platform)(nil)
)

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

// New opens the Grok home at root, which must be the one the CLI uses: the
// child inherits Ocman's environment unchanged so the user's settings apply.
func New(root, version string) (*Platform, error) {
	cli := "grok"
	if path, err := exec.LookPath(cli); err == nil {
		cli = path
	}
	return newPlatform(root, cli, acpexec.Options{
		Command: acpexec.Command{Executable: cli, Args: []string{"--no-auto-update", "agent", "--no-leader", "stdio"}},
		Version: version,
	})
}

func newPlatform(root, cli string, options acpexec.Options) (*Platform, error) {
	if !filepath.IsAbs(root) {
		return nil, errors.New("an absolute Grok home directory is required")
	}
	return &Platform{cli: cli, HistoryReader: acpexec.NewHistoryReader(acpexec.HistoryConfig{
		PlatformID: ID,
		SourceKey:  filepath.Clean(root),
		Name:       platforms.DisplayName(ID),
		Options:    options,
		Prepare:    signIn,
		Busy:       heldElsewhere,
		Origin:     origin,
	})}, nil
}

// signIn selects the user's saved login, or their API key. Grok lists sessions
// without it but refuses to load them.
func signIn(ctx context.Context, c *acpexec.Client) error {
	for _, method := range []acp.AuthMethodId{"cached_token", "xai.api_key"} {
		_, err := c.Authenticate(ctx, acp.AuthenticateRequest{MethodId: method, Meta: acp.Meta{"headless": json.RawMessage("true")}})
		if !errors.Is(err, platforms.ErrUnsupported) {
			return err
		}
	}
	return errors.New("not signed in to Grok; run grok login on the machine running Ocman")
}

// heldElsewhere recognizes the refusal for a session open in another Grok.
func heldElsewhere(err error) bool {
	var rpc *acp.RequestError
	var data struct {
		Code string `json:"code"`
	}
	return errors.As(err, &rpc) && json.Unmarshal(rpc.Data, &data) == nil && data.Code == "held_by_other_process"
}

// origin reads the message ID and time Grok reports in _meta.
func origin(p acp.SessionNotification) (string, int64) {
	id := ""
	if u := p.Update.UserMessageChunk; u != nil {
		_ = json.Unmarshal(u.Meta["messageId"], &id)
	}
	at := int64(0)
	_ = json.Unmarshal(p.Meta["agentTimestampMs"], &at)
	return id, max(at, 0)
}

func (*Platform) ID() platforms.ID    { return ID }
func (*Platform) DisplayName() string { return platforms.DisplayName(ID) }
func (p *Platform) Available(context.Context) bool {
	_, err := exec.LookPath(p.cli)
	return err == nil
}
func (*Platform) Capabilities() platforms.Capabilities { return platforms.Capabilities{} }

// Close stops the history process.
func (p *Platform) Close() { _ = p.HistoryReader.Close() }

// Sessions is the runtime inventory, and Ocman runs no Grok sessions.
func (*Platform) Sessions(context.Context, string, int64) ([]db.Session, error) { return nil, nil }

func (*Platform) SessionLifecycle(context.Context, string) (*platforms.SessionLifecycle, error) {
	return &platforms.SessionLifecycle{ReadOnly: true, Status: db.StatusDone}, nil
}
func (*Platform) SessionAccess(context.Context, string) (platforms.SessionAccess, error) {
	return platforms.SessionReadOnly, nil
}

func (*Platform) ProxyEvents(context.Context, string, io.Writer, func()) error {
	return platforms.ErrUnsupported
}
func (*Platform) LiveStatus(string) *platforms.LiveState { return nil }
func (*Platform) ListPermissions(context.Context, string) ([]platforms.LivePrompt, error) {
	return nil, nil
}
func (*Platform) ListQuestions(context.Context, string) ([]platforms.LivePrompt, error) {
	return nil, nil
}
func (*Platform) SendMessage(context.Context, platforms.SendMessageRequest) error {
	return platforms.ErrUnsupported
}
func (*Platform) ExecuteCommand(context.Context, platforms.ExecuteCommandRequest) error {
	return platforms.ErrUnsupported
}
func (*Platform) RunShell(context.Context, platforms.RunShellRequest) error {
	return platforms.ErrUnsupported
}
func (*Platform) RespondPermission(context.Context, platforms.RespondPermissionRequest) error {
	return platforms.ErrNotFound
}
func (*Platform) RespondQuestion(context.Context, platforms.RespondQuestionRequest) error {
	return platforms.ErrNotFound
}
func (*Platform) RejectQuestion(context.Context, platforms.RejectQuestionRequest) error {
	return platforms.ErrNotFound
}
func (*Platform) Abort(context.Context, platforms.AbortRequest) error {
	return platforms.ErrUnsupported
}
func (*Platform) RenameSession(context.Context, platforms.RenameSessionRequest) error {
	return platforms.ErrUnsupported
}
func (*Platform) PermissionRules(context.Context, string) ([]platforms.PermissionRule, error) {
	return nil, platforms.ErrUnsupported
}
func (*Platform) SetPermissionRules(context.Context, platforms.SetPermissionRulesRequest) error {
	return platforms.ErrUnsupported
}
func (*Platform) Compact(context.Context, platforms.CompactRequest) error {
	return platforms.ErrUnsupported
}
func (*Platform) ForkSession(context.Context, platforms.ForkSessionRequest) (*platforms.CreateSessionResponse, error) {
	return nil, platforms.ErrUnsupported
}
func (*Platform) MoveSession(context.Context, platforms.MoveSessionRequest) error {
	return platforms.ErrUnsupported
}
func (*Platform) CreateSession(context.Context, platforms.CreateSessionRequest) (*platforms.CreateSessionResponse, error) {
	return nil, errors.Join(platforms.ErrCreationRejected, platforms.ErrUnsupported)
}
