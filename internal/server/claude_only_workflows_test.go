package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/hostsvc"
	internalmcp "github.com/ocman/ocman/internal/mcp"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/remote"
	plugins "github.com/ocman/ocman/sdk/protocol"
)

// Claude-only and mixed-platform user workflows (FR-1/2/4, AD-1/13).

// A create without a platform follows the default, and one made from a
// calling session follows that session's platform, not the default.
func TestClaudeMCPCreateDefaultsAndCallingSession(t *testing.T) {
	srv, adapter, _ := newClaudeServer(t)
	repo := claudeRepo(t)
	svc := sessionMCPService{server: srv}
	first, err := svc.CreateSession(t.Context(), internalmcp.CreateSessionRequest{Directory: repo, Prompt: "Reply with exactly SPIKE_OK."})
	if err != nil || first.Platform != "claudecode" {
		t.Fatalf("Claude-only default create = %+v, %v", first, err)
	}
	detail, err := adapter.RuntimeDetail(t.Context(), first.SessionID, 1, 0)
	if err != nil || !detail.Session.LiveConnection {
		t.Fatalf("launched session = %+v, %v; want a live connection", detail, err)
	}
	// With OpenCode enabled the default moves to it, but a child of the
	// Claude session stays on Claude.
	srv.registry.Register(&fakePlatform{PlatformID: "opencode"})
	child, err := svc.CreateSession(t.Context(), internalmcp.CreateSessionRequest{SessionID: first.SessionID, Directory: repo, Prompt: "again"})
	if err != nil || child.Platform != "claudecode" {
		t.Fatalf("calling-session create = %+v, %v", child, err)
	}
	// Both default creates can start asynchronous branch naming. Wait for that
	// Git work before TempDir removes the repository during test cleanup.
	for _, created := range []internalmcp.CreatedSession{first, child} {
		if created.Directory == repo {
			continue
		}
		waitClaude(t, "default worktree naming", func() bool {
			trees, err := srv.router().Local().ListWorktrees(t.Context(), repo)
			if err != nil {
				t.Fatal(err)
			}
			for _, tree := range trees {
				if tree.Path == created.Directory {
					return !strings.HasPrefix(tree.Branch, "session-")
				}
			}
			return false
		})
	}
}

// readOnlyPlatform reports every session read-only, like a Claude session
// started in a terminal.
type readOnlyPlatform struct{ *fakePlatform }

func (readOnlyPlatform) SessionLifecycle(context.Context, string) (*platforms.SessionLifecycle, error) {
	return &platforms.SessionLifecycle{Status: db.StatusDone, ReadOnly: true}, nil
}

func TestQueueRefusesReadOnlySession(t *testing.T) {
	srv, reg := newSessionsTestServer(t)
	reg.Register(readOnlyPlatform{&fakePlatform{PlatformID: "claudecode"}})
	err := srv.enqueueFollowUp(t.Context(), "claudecode", platforms.SendMessageRequest{SessionID: "terminal", Message: "hi"})
	var upstream *platforms.UpstreamError
	if !errors.As(err, &upstream) || upstream.Status != http.StatusForbidden {
		t.Fatalf("enqueue = %v, want refused", err)
	}
	if held, _ := srv.queueSvc().List(t.Context(), "claudecode", "terminal"); len(held) != 0 {
		t.Fatalf("held = %+v", held)
	}
}

// The plugin catalog follows the installation's platform, and never
// ensures OpenCode when it is disabled.
func TestPluginProjectCatalogUsesInstallationPlatform(t *testing.T) {
	srv, reg := newSessionsTestServer(t)
	host := &createPathHost{}
	srv.hostRouter = hostsvc.NewRouter(host)
	reg.Register(&fakePlatform{PlatformID: "claudecode", DirectoryCatalogFn: func(req platforms.DirectoryCatalogRequest) (*platforms.DirectoryCatalog, error) {
		if req.Directory != "/repo" {
			t.Fatalf("catalog directory = %q", req.Directory)
		}
		return &platforms.DirectoryCatalog{Agents: []platforms.AgentCatalogEntry{{Name: "general"}},
			Models: &platforms.SessionModelsResponse{Models: []platforms.SessionModel{{Provider: "anthropic", Model: "haiku"}}}}, nil
	}})
	input := func(platform string) remote.PluginInput {
		values := map[string]json.RawMessage{"directory": json.RawMessage(`"/repo"`)}
		if platform != "" {
			values["platform"], _ = json.Marshal(platform)
		}
		return remote.PluginInput{Values: values}
	}
	catalog := func(platform string) remote.PluginResponse {
		return srv.pluginsModule().RemoteOperation(t.Context(), remote.PluginRequest{Operation: "project-catalog", PluginID: "org.ocman.slack", Input: input(platform)})
	}
	for _, platform := range []string{"", "claudecode"} {
		if got := catalog(platform); got.Error != nil || string(got.Value) != `{"agents":["general"],"models":["anthropic/haiku"]}` {
			t.Fatalf("catalog(%q) = %s, %v", platform, got.Value, got.Error)
		}
	}
	if got := catalog("opencode"); got.Error == nil || got.Error.Category != plugins.ErrorInvalidArgument {
		t.Fatalf("disabled OpenCode catalog = %+v", got)
	}
	if host.ensured != "" {
		t.Fatalf("ensured %q", host.ensured)
	}
}

// Without OpenCode, its settings answer without discovering an instance.
func TestOpenCodeSettingsWithoutOpenCode(t *testing.T) {
	srv, reg := newSessionsTestServer(t)
	reg.Register(&fakePlatform{PlatformID: "claudecode"})
	if reason := srv.mcpUnavailableReason(); reason == "" {
		t.Fatal("MCP config offered without OpenCode")
	}
	rec := httptest.NewRecorder()
	srv.handleMCPConfigInstall(rec, httptest.NewRequest(http.MethodPost, "/api/mcp/config/install", nil))
	if rec.Code != http.StatusConflict {
		t.Fatalf("install = %d", rec.Code)
	}
	if srv.aaSvc() == nil || srv.openCodeEnabled() {
		t.Fatal("OpenCode reported enabled")
	}
}
