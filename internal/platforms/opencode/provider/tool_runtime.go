package opencode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// CheckToolRuntime uses this connection's authenticated client and effective workspace.
func (a *Adapter) CheckToolRuntime(ctx context.Context, endpoint, directory, expectedURL string, reconnect bool) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return checkOpenCodeToolRuntime(ctx, a.client(), endpoint, directory, expectedURL, reconnect)
}

func checkOpenCodeToolRuntime(ctx context.Context, client *http.Client, endpoint, directory, expectedURL string, reconnect bool) error {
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
		return errors.New("OpenCode workspace is not configured for the active Ocman MCP listener")
	}
	if entry.Disabled || entry.Codemode == nil || *entry.Codemode {
		return errors.New("OpenCode workspace must enable Ocman MCP with Code Mode off")
	}
	status := func() (bool, error) {
		// A cold v2 location exposes config before MCP registers its servers.
		// Reconnecting during that window returns 404; a pending server is
		// already connecting. Wait within the readiness probe's deadline.
		for {
			var statuses map[string]struct{ Status string }
			if err := request(http.MethodGet, "/mcp", &statuses); err != nil {
				return false, err
			}
			switch statuses["ocman"].Status {
			case "connected":
				return true, nil
			case "", "pending":
				select {
				case <-ctx.Done():
					return false, fmt.Errorf("OpenCode Ocman MCP did not finish starting: %w", ctx.Err())
				case <-time.After(50 * time.Millisecond):
				}
			default:
				return false, nil
			}
		}
	}
	ready, err := status()
	if ready || err != nil {
		return err
	}
	if !reconnect {
		return errors.New("OpenCode is not connected to the web MCP fallback")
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
