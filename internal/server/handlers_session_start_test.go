package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
)

func startTestServer(t *testing.T, ensure *ensureHost) (*Server, *platforms.Registry) {
	t.Helper()
	srv, reg := newSessionsTestServer(t)
	if ensure == nil {
		ensure = &ensureHost{ensure: func(_ context.Context, req hostsvc.EnsureProjectOpencodeRequest) (*hostsvc.EnsureRuntimeResult, error) {
			return &hostsvc.EnsureRuntimeResult{Endpoint: "http://127.0.0.1:7788", RepoRoot: req.ProjectDir}, nil
		}}
	}
	srv.hostRouter = hostsvc.NewRouter(ensure)
	return srv, reg
}

// Opening the new-conversation composer (or picking another machine)
// only reads catalogs: it must never launch OpenCode. The instance starts
// with the first submission (/api/sessions/start).
func TestPrepareSessionReturnsCatalogWithoutLaunching(t *testing.T) {
	ensures := 0
	srv, reg := startTestServer(t, &ensureHost{ensure: func(_ context.Context, req hostsvc.EnsureProjectOpencodeRequest) (*hostsvc.EnsureRuntimeResult, error) {
		ensures++
		return &hostsvc.EnsureRuntimeResult{Endpoint: "http://127.0.0.1:7788", RepoRoot: req.ProjectDir}, nil
	}})
	var asked platforms.DirectoryCatalogRequest
	reg.Register(&fakePlatform{PlatformID: "opencode", DirectoryCatalogFn: func(req platforms.DirectoryCatalogRequest) (*platforms.DirectoryCatalog, error) {
		asked = req
		return &platforms.DirectoryCatalog{
			Agents:       []platforms.AgentCatalogEntry{{Name: "build"}},
			DefaultAgent: "plan", DefaultModel: "anthropic/claude", LiveConnection: true,
		}, nil
	}})
	w := httptest.NewRecorder()
	srv.sessionLifecycleModule().HandlePrepareSession(w, httptest.NewRequest(http.MethodPost, "/api/sessions/prepare",
		strings.NewReader(`{"platform":"opencode","directory":"/src/.worktrees/repo/feat"}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	// Catalogs come from whatever instance is already running (discovery).
	if ensures != 0 || asked.Directory != "/src/.worktrees/repo/feat" || asked.Port != "" {
		t.Fatalf("ensures=%d, catalog for %+v", ensures, asked)
	}
	var resp struct {
		Platform     string                          `json:"platform"`
		Agents       []platforms.AgentCatalogEntry   `json:"agents"`
		Commands     []platforms.SlashCommandEntry   `json:"commands"`
		Models       platforms.SessionModelsResponse `json:"models"`
		DefaultAgent string                          `json:"defaultAgent"`
		Live         bool                            `json:"liveConnection"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	// nil catalogs are normalized to empty arrays for the client.
	if resp.Platform != "opencode" || len(resp.Agents) != 1 || resp.Commands == nil || resp.Models.Models == nil || resp.DefaultAgent != "plan" || !resp.Live {
		t.Fatalf("response = %s", w.Body.String())
	}
}

func TestPrepareSessionRejectsBadInput(t *testing.T) {
	srv, reg := startTestServer(t, nil)
	reg.Register(&fakePlatform{PlatformID: "opencode"})
	for name, body := range map[string]string{
		"relative":         `{"platform":"opencode","directory":"repo"}`,
		"missing":          `{"platform":"opencode"}`,
		"unknown platform": `{"platform":"nope","directory":"/repo"}`,
	} {
		t.Run(name, func(t *testing.T) {
			w := httptest.NewRecorder()
			srv.sessionLifecycleModule().HandlePrepareSession(w, httptest.NewRequest(http.MethodPost, "/api/sessions/prepare", strings.NewReader(body)))
			if w.Code != http.StatusBadRequest {
				t.Fatalf("status %d: %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestStartSessionWorktreeFailsClosedForDisconnectedOwner(t *testing.T) {
	srv, _ := newSessionsTestServer(t)
	srv.hostRouter = hostsvc.NewRouter(nil)
	w := httptest.NewRecorder()
	srv.sessionLifecycleModule().HandleStartSession(w, httptest.NewRequest(http.MethodPost, "/api/sessions/start",
		strings.NewReader(`{"platform":"r-gone:opencode","directory":"/remote/repo","worktree":true}`)))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
}

func TestSessionLaunchRoutesRejectUntrustedClients(t *testing.T) {
	for _, path := range []string{"/api/sessions/prepare", "/api/sessions/start"} {
		for _, peer := range []string{"192.0.2.1:1234", "127.0.0.1:1234"} {
			t.Run(path+peer, func(t *testing.T) {
				calls := 0
				srv, reg := startTestServer(t, &ensureHost{ensure: func(_ context.Context, req hostsvc.EnsureProjectOpencodeRequest) (*hostsvc.EnsureRuntimeResult, error) {
					calls++
					return &hostsvc.EnsureRuntimeResult{Endpoint: "http://127.0.0.1:7788", RepoRoot: req.ProjectDir}, nil
				}})
				reg.Register(&fakePlatform{PlatformID: "opencode"})
				mux, err := srv.routes()
				if err != nil {
					t.Fatal(err)
				}
				r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"directory":"/repo","platform":"opencode"}`))
				r.RemoteAddr = peer
				if peer == "127.0.0.1:1234" {
					r.Header.Set("Origin", "https://evil.example")
				}
				w := httptest.NewRecorder()
				mux.ServeHTTP(w, r)
				if w.Code != http.StatusForbidden || calls != 0 {
					t.Fatalf("status=%d host calls=%d: %s", w.Code, calls, w.Body.String())
				}
			})
		}
	}
}

func TestLocalSessionLaunchWithConnectedRemote(t *testing.T) {
	for _, prepare := range []bool{true, false} {
		t.Run(map[bool]string{true: "prepare", false: "start"}[prepare], func(t *testing.T) {
			srv, reg := startTestServer(t, nil)
			reg.Register(&fakePlatform{PlatformID: "opencode", CreateSessionFn: func(platforms.CreateSessionRequest) (*platforms.CreateSessionResponse, error) {
				return &platforms.CreateSessionResponse{ID: "local-created"}, nil
			}})
			reg.Register(&fakePlatform{PlatformID: "r-box:opencode", CreateSessionFn: func(platforms.CreateSessionRequest) (*platforms.CreateSessionResponse, error) {
				t.Fatal("local draft must never create on the remote")
				return nil, nil
			}})
			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"directory":"/repo"}`))
			if prepare {
				srv.sessionLifecycleModule().HandlePrepareSession(w, r)
			} else {
				srv.sessionLifecycleModule().HandleStartSession(w, r)
			}
			if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"platform":"opencode"`) {
				t.Fatalf("status %d: %s", w.Code, w.Body.String())
			}
		})
	}
}

// A Claude target on a disconnected remote fails closed like OpenCode does:
// an explicit remoteId never degrades to the hub.
func TestClaudeRemoteFailsClosedWhenDisconnected(t *testing.T) {
	srv, _ := newSessionsTestServer(t)
	srv.hostRouter = hostsvc.NewRouter(nil)
	for _, tc := range []struct {
		name    string
		handler http.HandlerFunc
		path    string
		body    string
	}{
		{"prepare", srv.sessionLifecycleModule().HandlePrepareSession, "/api/sessions/prepare", `{"platform":"r-gone:claudecode","remoteId":"gone","directory":"/remote/repo"}`},
		{"start", srv.sessionLifecycleModule().HandleStartSession, "/api/sessions/start", `{"platform":"r-gone:claudecode","remoteId":"gone","directory":"/remote/repo","prompt":"hi"}`},
		{"start worktree", srv.sessionLifecycleModule().HandleStartSession, "/api/sessions/start", `{"platform":"r-gone:claudecode","remoteId":"gone","directory":"/remote/repo","worktree":true}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			tc.handler(w, httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body)))
			if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "remote_not_connected") {
				t.Fatalf("status %d: %s", w.Code, w.Body.String())
			}
		})
	}
}
