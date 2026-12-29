package server

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

const defaultAgentKey = "session.default_agent"

var defaultAgentOptions = knownAgentOptions

func knownAgentOptions(ctx context.Context, adapters []platforms.Platform, directories []string) []string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	known := map[string]bool{"build": true, "plan": true}
	for _, adapter := range adapters {
		if owner, _ := platforms.SplitPlatformID(string(adapter.ID())); owner != "" {
			continue
		}
		if reader, ok := adapter.(platforms.AgentOptionsReader); ok {
			for _, agent := range reader.AgentOptions(ctx, directories) {
				known[agent] = true
			}
		}
	}
	agents := make([]string, 0, len(known))
	for agent := range known {
		agents = append(agents, agent)
	}
	sort.Strings(agents)
	return agents
}

// Reading a directory's agent catalog can make the runtime load that whole
// location, including its MCP servers, and keep it loaded for an hour. Global
// suggestions must not do that for every directory that ever held a session.
const maxAgentCatalogDirectories = 10

// agentCatalogDirectories picks the most recently used existing projects from
// stored directories, which are ordered by recency. Worktrees count as their
// project. Private plugin workspaces are not inputs to global suggestions, even
// after the plugin removes its source.
func agentCatalogDirectories(stored []string, pluginRoot string, exists func(string) bool) []string {
	directories := make([]string, 0, maxAgentCatalogDirectories)
	for _, directory := range stored {
		if len(directories) == maxAgentCatalogDirectories {
			break
		}
		if pluginRoot != "" {
			if rel, err := filepath.Rel(pluginRoot, directory); err == nil && filepath.IsLocal(rel) {
				continue
			}
		}
		project := state.ProjectRootForDirectory(directory)
		if slices.Contains(directories, project) || !exists(project) {
			continue
		}
		directories = append(directories, project)
	}
	return directories
}

func (s *Server) defaultAgent(ctx context.Context) (string, error) {
	value, _, err := s.stateDB.GetSetting(ctx, defaultAgentKey)
	if value == "" {
		value = "build"
	}
	return value, err
}

type defaultAgentBody struct {
	DefaultAgent string `json:"defaultAgent"`
}

func (s *Server) defaultAgentSetting() httpx.SettingRoute[defaultAgentBody] {
	return httpx.SettingRoute[defaultAgentBody]{
		Name:      "default agent",
		Available: s.hasStateDB,
		Get: func(ctx context.Context) (any, error) {
			agent, err := s.defaultAgent(ctx)
			if err != nil {
				return nil, err
			}
			var directories []string
			if host, ok := s.router().Local().(hostsvc.DirectoryChecker); ok {
				directories = agentCatalogDirectories(s.storedDirectories(ctx), s.stateDB.PluginDataRoot(),
					func(directory string) bool { return host.DirectoryExists(ctx, directory) })
			}
			var adapters []platforms.Platform
			if s.registry != nil {
				adapters = s.registry.Platforms()
			}
			return map[string]any{"defaultAgent": agent, "agents": defaultAgentOptions(ctx, adapters, directories)}, nil
		},
		Validate: func(body *defaultAgentBody) error {
			body.DefaultAgent = strings.TrimSpace(body.DefaultAgent)
			if body.DefaultAgent == "" || len(body.DefaultAgent) > 128 || strings.ContainsFunc(body.DefaultAgent, unicode.IsControl) {
				return errors.New("defaultAgent must be a non-empty agent name of at most 128 bytes")
			}
			return nil
		},
		Set: func(ctx context.Context, body defaultAgentBody) error {
			return s.stateDB.SetSetting(ctx, defaultAgentKey, body.DefaultAgent)
		},
	}
}

type settingsResponse struct {
	http.ResponseWriter
	status int
}

func (w *settingsResponse) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *settingsResponse) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// settingsHandler invalidates every client's settings cache after a successful save.
func (s *Server) settingsHandler(handler http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		response := &settingsResponse{ResponseWriter: w, status: http.StatusOK}
		handler(response, r)
		if r.Method == http.MethodPost && response.status < 300 {
			s.BroadcastSettingsChanged()
		}
	}
}

func (s *Server) BroadcastSettingsChanged() {
	s.broadcastGlobalEvent("ocman.settings.changed", []byte(`{}`))
}
