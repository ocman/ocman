package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/hostsvc"
	internalmcp "github.com/ocman/ocman/internal/mcp"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

type createPathHost struct {
	hostsvc.Host
	owner     string
	ensured   string
	worktree  hostsvc.WorktreeSessionRequest
	ensureErr error
}

func (*createPathHost) Capabilities() hostsvc.HostCaps { return hostsvc.HostCaps{} }

func (h *createPathHost) RemoteID() string {
	if h.owner == "" {
		return "local"
	}
	return h.owner
}
func (h *createPathHost) EnsureRuntime(_ context.Context, platform, _ string) (*hostsvc.EnsureRuntimeResult, error) {
	h.ensured = platform
	if h.ensureErr != nil {
		return nil, h.ensureErr
	}
	return &hostsvc.EnsureRuntimeResult{Endpoint: "unix:///tmp/fake.sock"}, nil
}

func TestProviderEnsureFailureStopsCreate(t *testing.T) {
	for _, path := range []string{"start", "mcp"} {
		t.Run(path, func(t *testing.T) {
			srv, reg := newSessionsTestServer(t)
			host := &createPathHost{ensureErr: errors.New("provider launch failed")}
			srv.hostRouter = hostsvc.NewRouter(host)
			creates := 0
			reg.Register(&fakePlatform{PlatformID: "fake-provider", CreateSessionFn: func(platforms.CreateSessionRequest) (*platforms.CreateSessionResponse, error) {
				creates++
				return &platforms.CreateSessionResponse{ID: "child"}, nil
			}})
			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"directory":"/repo","platform":"fake-provider"}`))
			switch path {
			case "start":
				srv.sessionLifecycleModule().HandleStartSession(w, r)
			case "mcp":
				_, err := (sessionMCPService{server: srv}).CreateSession(t.Context(), internalmcp.CreateSessionRequest{Platform: "fake-provider", Directory: "/repo", Prompt: "hello"})
				if !errors.Is(err, host.ensureErr) {
					t.Errorf("MCP error = %v", err)
				}
			}
			if creates != 0 {
				t.Fatalf("created %d sessions after runtime launch failed", creates)
			}
			if path != "mcp" && w.Code == http.StatusOK {
				t.Fatal("launch failure returned success")
			}
		})
	}
}
func (h *createPathHost) CreateWorktreeSession(_ context.Context, req hostsvc.WorktreeSessionRequest) (*hostsvc.WorktreeSessionResult, error) {
	h.worktree = req
	return &hostsvc.WorktreeSessionResult{SessionID: "child", WorktreePath: "/repo/worktree", Branch: req.Branch}, nil
}

func TestCreateDefaultAndOwner(t *testing.T) {
	srv, reg := newSessionsTestServer(t)
	reg.Register(&fakePlatform{PlatformID: "fake-provider", CreateSessionFn: func(platforms.CreateSessionRequest) (*platforms.CreateSessionResponse, error) {
		return &platforms.CreateSessionResponse{ID: "child"}, nil
	}, SendMessageFn: func(platforms.SendMessageRequest) error { return nil }})
	if err := srv.stateDB.SetSetting(t.Context(), state.DefaultPlatformSetting, "fake-provider"); err != nil {
		t.Fatal(err)
	}
	host := &createPathHost{owner: "box"}
	id, base, err := srv.createPlatform(t.Context(), host, "", "")
	if err != nil || id != "r-box:fake-provider" || base != "fake-provider" {
		t.Fatalf("default = %q %q, %v", id, base, err)
	}
	if _, _, err := srv.createPlatform(t.Context(), host, "r-other:fake-provider", ""); err == nil {
		t.Fatal("wrong owner accepted")
	}
	for _, body := range []string{`{"directory":"/repo"}`, `{"directory":"/repo","platform":"fake-provider","send":{"message":"hello","model":"openai/test"}}`} {
		srv.hostRouter = hostsvc.NewRouter(&createPathHost{})
		w := httptest.NewRecorder()
		srv.sessionLifecycleModule().HandleStartSession(w, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)))
		var result map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result["platform"] != "fake-provider" {
			t.Fatalf("default start = %s, %v", w.Body.String(), err)
		}
	}
	_ = srv.stateDB.Close()
	if _, _, err := srv.createPlatform(t.Context(), host, "", ""); err == nil {
		t.Fatal("default read error swallowed")
	}
}

// The first prompt's model picks the platform of a new conversation, and a
// model contradicting the named platform is refused before anything launches.
func TestStartPlatformFollowsModel(t *testing.T) {
	srv, reg := newSessionsTestServer(t)
	host := &createPathHost{}
	srv.hostRouter = hostsvc.NewRouter(host)
	var sent platforms.SendMessageRequest
	reg.Register(&fakePlatform{PlatformID: "fake-provider",
		CreateSessionFn: func(platforms.CreateSessionRequest) (*platforms.CreateSessionResponse, error) {
			return &platforms.CreateSessionResponse{ID: "child"}, nil
		},
		SendMessageFn: func(req platforms.SendMessageRequest) error { sent = req; return nil },
	})
	w := httptest.NewRecorder()
	srv.sessionLifecycleModule().HandleStartSession(w, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"directory":"/repo","send":{"message":"hi","model":"fake-provider:acme/m"}}`)))
	if !strings.Contains(w.Body.String(), `"platform":"fake-provider"`) || host.ensured != "fake-provider" || sent.Model != "acme/m" {
		t.Fatalf("start = %d %s, ensured %q, sent %+v", w.Code, w.Body.String(), host.ensured, sent)
	}
	host.ensured = ""
	w = httptest.NewRecorder()
	srv.sessionLifecycleModule().HandleStartSession(w, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"directory":"/repo","platform":"opencode","send":{"message":"hi","model":"fake-provider:acme/m"}}`)))
	if w.Code != http.StatusBadRequest || host.ensured != "" {
		t.Fatalf("mismatch = %d %s, ensured %q", w.Code, w.Body.String(), host.ensured)
	}
}
