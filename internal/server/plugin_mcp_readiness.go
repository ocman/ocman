package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ocman/ocman/internal/platforms"
)

func (s *Server) checkPluginToolRuntime(ctx context.Context, base, endpoint, directory string) error {
	if base != string(platforms.OpenCodeID) {
		return nil // other runtimes receive their MCP configuration from Ocman
	}
	if s.mcpClientTokenFile() == "" {
		return errors.New("dedicated Ocman MCP listener is unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	client := &http.Client{Transport: s.openCodeAuth.Transport(http.DefaultTransport)}
	return checkOpenCodeToolRuntime(ctx, client, endpoint, directory, s.mcpServerURL())
}

func checkOpenCodeToolRuntime(ctx context.Context, client *http.Client, endpoint, directory, expectedURL string) error {
	request := func(method, path string, out any) error {
		req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(endpoint, "/")+path+"?"+url.Values{"directory": {directory}}.Encode(), nil)
		if err != nil {
			return errors.New("invalid OpenCode runtime address")
		}
		res, err := client.Do(req)
		if err != nil {
			return fmt.Errorf("OpenCode %s request failed", path)
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK && (method != http.MethodPost || res.StatusCode != http.StatusNoContent) {
			return fmt.Errorf("OpenCode %s returned HTTP %d", path, res.StatusCode)
		}
		if out != nil && json.NewDecoder(res.Body).Decode(out) != nil {
			return fmt.Errorf("invalid OpenCode %s response", path)
		}
		return nil
	}
	var config struct {
		MCP map[string]struct {
			URL      string `json:"url"`
			Disabled bool   `json:"disabled"`
			Codemode *bool  `json:"codemode"`
		} `json:"mcp"`
	}
	if err := request(http.MethodGet, "/config", &config); err != nil {
		return err
	}
	entry := config.MCP["ocman"]
	if entry.URL != expectedURL {
		return errors.New("OpenCode workspace is not configured for the dedicated Ocman MCP listener")
	}
	if entry.Disabled || entry.Codemode == nil || *entry.Codemode {
		return errors.New("OpenCode workspace must enable Ocman MCP with Code Mode off")
	}
	status := func() (bool, error) {
		var statuses map[string]struct{ Status string }
		if err := request(http.MethodGet, "/mcp", &statuses); err != nil {
			return false, err
		}
		return statuses["ocman"].Status == "connected", nil
	}
	ready, err := status()
	if ready || err != nil {
		return err
	}
	// An existing workspace may retain the failed connection across a restart.
	// Reconnect only the known local endpoint and recheck before prompting.
	if err := request(http.MethodPost, "/mcp/ocman/connect", nil); err != nil {
		return err
	}
	if ready, err = status(); err != nil {
		return err
	}
	if !ready {
		return errors.New("OpenCode did not reconnect to Ocman MCP")
	}
	return nil
}
