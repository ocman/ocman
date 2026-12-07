package server

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/hostsvc"
	internalmcp "github.com/ocman/ocman/internal/mcp"
	"github.com/ocman/ocman/internal/platforms"
)

func mcpTestCatalog(models ...string) func(platforms.DirectoryCatalogRequest) (*platforms.DirectoryCatalog, error) {
	return func(platforms.DirectoryCatalogRequest) (*platforms.DirectoryCatalog, error) {
		catalog := &platforms.DirectoryCatalog{Models: &platforms.SessionModelsResponse{HasProviders: true}}
		for _, model := range models {
			provider, id, _ := strings.Cut(model, "/")
			catalog.Models.Models = append(catalog.Models.Models, platforms.SessionModel{Provider: provider, Model: id, IsAvailable: true})
		}
		return catalog, nil
	}
}

func TestMCPCreateRejectsUnresolvedSelectionBeforeLaunch(t *testing.T) {
	for _, scenario := range []string{"unknown platform", "platform mismatch", "unknown model", "unavailable model", "catalog error", "missing catalog", "missing models"} {
		t.Run(scenario, func(t *testing.T) {
			srv, reg := newSessionsTestServer(t)
			launched := false
			srv.hostRouter = hostsvc.NewRouter(&mcpCreateHost{ensureHost: &ensureHost{ensure: func(context.Context, hostsvc.EnsureProjectOpencodeRequest) (*hostsvc.EnsureRuntimeResult, error) {
				launched = true
				return &hostsvc.EnsureRuntimeResult{}, nil
			}}})
			reg.Register(&fakePlatform{PlatformID: "opencode",
				DirectoryCatalogFn: func(req platforms.DirectoryCatalogRequest) (*platforms.DirectoryCatalog, error) {
					switch scenario {
					case "catalog error":
						return nil, errors.New("catalog unavailable")
					case "missing catalog":
						return nil, nil
					case "missing models":
						return &platforms.DirectoryCatalog{}, nil
					}
					catalog, _ := mcpTestCatalog("anthropic/opus")(req)
					catalog.Models.Models[0].IsAvailable = scenario != "unavailable model"
					return catalog, nil
				},
				CreateSessionFn: func(platforms.CreateSessionRequest) (*platforms.CreateSessionResponse, error) {
					launched = true
					return &platforms.CreateSessionResponse{ID: "child"}, nil
				},
				SendMessageFn: func(platforms.SendMessageRequest) error { launched = true; return nil },
			})
			platform, model := "opencode", "anthropic/opus"
			if scenario == "unknown platform" {
				platform = "claude"
			}
			if scenario == "unknown model" {
				model = "anthropic/misspelled-opus"
			}
			if scenario == "platform mismatch" {
				model = "claudecode:anthropic/opus"
			}
			worktree := false
			got, err := (sessionMCPService{srv}).CreateSession(t.Context(), internalmcp.CreateSessionRequest{
				Platform: platform, Model: model, Directory: "/repo", Prompt: "investigate", Worktree: &worktree,
			})
			if !errors.Is(err, internalmcp.ErrInvalidSessionCreate) || !strings.Contains(err.Error(), "ask the user") || launched || got.SessionID != "" {
				t.Fatalf("unresolved selection must ask before launch: created=%+v err=%v launched=%v", got, err, launched)
			}
		})
	}
}
