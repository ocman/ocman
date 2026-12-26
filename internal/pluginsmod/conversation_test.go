package pluginsmod

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
	plugins "github.com/ocman/ocman/sdk/protocol"
)

type stubHost struct {
	hostsvc.Host
	ensured *string
}

func (h stubHost) EnsureRuntime(_ context.Context, platform, dir string) (*hostsvc.EnsureRuntimeResult, error) {
	if h.ensured != nil {
		*h.ensured = platform
	}
	return &hostsvc.EnsureRuntimeResult{Endpoint: "http://127.0.0.1:1234", RepoRoot: dir}, nil
}

// localPlatforms resolves platforms as the server does for this machine:
// empty means opencode, and only the listed ones are registered.
func localPlatforms(ids ...string) (func(context.Context, hostsvc.Host, string, string) (string, string, error), func(string) (platforms.Platform, bool)) {
	create := func(_ context.Context, _ hostsvc.Host, requested, model string) (string, string, error) {
		requested, err := platforms.PlatformForModel(requested, model)
		if err != nil {
			return "", "", err
		}
		if requested == "" {
			requested = "opencode"
		}
		return requested, requested, nil
	}
	lookup := func(id string) (platforms.Platform, bool) {
		for _, known := range ids {
			if id == known {
				return nil, true
			}
		}
		return nil, false
	}
	return create, lookup
}

type stubSessions struct {
	Sessions
	created []platforms.CreateSessionRequest
}

func (s *stubSessions) Create(_ context.Context, platformID string, req platforms.CreateSessionRequest) (*platforms.CreateSessionResponse, error) {
	s.created = append(s.created, req)
	return &platforms.CreateSessionResponse{ID: "ses-chat"}, nil
}

func (s *stubSessions) CreateConfigured(ctx context.Context, platformID string, req platforms.CreateSessionRequest, _ []platforms.PermissionRule) (*platforms.CreateSessionResponse, error) {
	return s.Create(ctx, platformID, req)
}

// The installation's platform value picks the session's platform; an invalid
// or unregistered one creates nothing.
func TestConversationPlatformValue(t *testing.T) {
	for raw, want := range map[string]string{`"claudecode"`: "claudecode", `17`: "", `"unknown"`: ""} {
		t.Run(raw, func(t *testing.T) {
			store, err := state.Open(filepath.Join(t.TempDir(), "state.db"), Schema)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = store.Close() })
			var ensured string
			create, lookup := localPlatforms("opencode", "claudecode")
			m := NewModule(Deps{
				Store: store, Local: func() hostsvc.Host { return stubHost{ensured: &ensured} }, Sessions: &stubSessions{},
				CreatePlatform: create, Platform: lookup,
				Enqueue: func(context.Context, string, bool, platforms.SendMessageRequest) error { return nil },
			})
			key := state.PluginConversationKey{PluginID: "p", AccountID: "a", ThreadID: "t"}
			_ = m.deliverConversationPrompt(t.Context(), key, "/repo", map[string]json.RawMessage{"platform": json.RawMessage(raw)}, plugins.ConversationMessage{Text: "hi"})
			linked, found, err := store.GetPluginConversation(t.Context(), key)
			if err != nil || found != (want != "") || linked.PlatformID != want || ensured != want {
				t.Fatalf("linked = %+v, found %v, runtime %q, %v", linked, found, ensured, err)
			}
		})
	}
}
