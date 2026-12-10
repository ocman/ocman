package ocruntime

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
)

// IdleReader is implemented by runtimes that can tell whether an instance
// has no foreground turns running.
type IdleReader interface {
	Idle(context.Context, *Instance) (bool, error)
}

// Idle reports whether the OpenCode v2 server at inst runs no foreground
// turn. Turn state lives in the server process, so a second server on the
// same database never reports another server's turns.
func (r *NativeRuntime) Idle(ctx context.Context, inst *Instance) (bool, error) {
	if inst == nil || inst.Endpoint == "" {
		return false, ErrProbeUnreachable
	}
	return serverIdle(ctx, r.probeClient(), inst.Endpoint)
}

func serverIdle(ctx context.Context, client *http.Client, endpoint string) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"/api/session/active", nil)
	if err != nil {
		return false, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("OpenCode active sessions: HTTP %d", resp.StatusCode)
	}
	var active struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&active); err != nil {
		return false, fmt.Errorf("OpenCode active sessions: %w", err)
	}
	if active.Data == nil {
		return false, fmt.Errorf("OpenCode active sessions: missing data")
	}
	return len(active.Data) == 0, nil
}
