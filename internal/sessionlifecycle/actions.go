package sessionlifecycle

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessionsvc"
)

func platformHint(r *http.Request) string {
	return strings.TrimSpace(r.URL.Query().Get("platform"))
}

func writeSessionError(w http.ResponseWriter, msg string, err error) {
	var ve *sessionsvc.ValidationError
	if errors.As(err, &ve) {
		http.Error(w, ve.Error(), http.StatusBadRequest)
		return
	}
	if errors.Is(err, sessionsvc.ErrNoPlatformAvailable) || errors.Is(err, platforms.ErrRemoteOffline) {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	httpx.WritePlatformError(w, msg, err)
}

func sessionAction[Req any](w http.ResponseWriter, r *http.Request, op string, fn func(context.Context, string, string, Req) error) {
	var req Req
	if !httpx.ReadJSON(w, r, httpx.MaxRequestBody, &req) {
		return
	}
	id, ok := httpx.SessionID(w, r)
	if !ok {
		return
	}
	if err := fn(r.Context(), platformHint(r), id, req); err != nil {
		writeSessionError(w, op, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (m *Module) HandleSessionCommand(w http.ResponseWriter, r *http.Request) {
	sessionAction(w, r, "executing command", func(ctx context.Context, plat, id string, req platforms.ExecuteCommandRequest) error {
		req.SessionID = id
		return m.d.Sessions().ExecuteCommand(ctx, plat, req)
	})
}

// HandleSessionShell runs a raw shell command in the session's working directory.
func (m *Module) HandleSessionShell(w http.ResponseWriter, r *http.Request) {
	sessionAction(w, r, "running shell command", func(ctx context.Context, plat, id string, req platforms.RunShellRequest) error {
		req.SessionID = id
		return m.d.Sessions().RunShell(ctx, plat, req)
	})
}

func (m *Module) HandleSessionRename(w http.ResponseWriter, r *http.Request) {
	sessionAction(w, r, "renaming session", func(ctx context.Context, plat, id string, req platforms.RenameSessionRequest) error {
		req.SessionID, req.OnlyIfUntitled = id, false
		return m.d.Sessions().Rename(ctx, plat, req)
	})
}

func (m *Module) HandleSessionAbort(w http.ResponseWriter, r *http.Request) {
	sessionID, ok := httpx.SessionID(w, r)
	if !ok {
		return
	}
	// A client dropping the connection must not cancel the stop it asked for.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 30*time.Second)
	defer cancel()
	if err := m.d.Sessions().Abort(ctx, platformHint(r), platforms.AbortRequest{SessionID: sessionID}); err != nil {
		writeSessionError(w, "aborting session", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (m *Module) HandleSessionRevert(w http.ResponseWriter, r *http.Request) {
	sessionAction(w, r, "reverting session", func(ctx context.Context, plat, id string, req platforms.RevertSessionRequest) error {
		req.SessionID = id
		return m.d.Sessions().Revert(ctx, plat, req)
	})
}

func (m *Module) HandleSessionUnrevert(w http.ResponseWriter, r *http.Request) {
	sessionID, ok := httpx.SessionID(w, r)
	if !ok {
		return
	}
	if err := m.d.Sessions().Unrevert(r.Context(), platformHint(r), platforms.UnrevertSessionRequest{SessionID: sessionID}); err != nil {
		writeSessionError(w, "restoring session", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (m *Module) HandleSessionCompact(w http.ResponseWriter, r *http.Request) {
	sessionAction(w, r, "compacting session", func(ctx context.Context, plat, id string, req platforms.CompactRequest) error {
		req.SessionID = id
		return m.d.Sessions().Compact(ctx, plat, req)
	})
}

// HandleSessionFork branches a session, optionally from a specific message.
func (m *Module) HandleSessionFork(w http.ResponseWriter, r *http.Request) {
	var req platforms.ForkSessionRequest
	if !httpx.ReadJSON(w, r, httpx.MaxRequestBody, &req) {
		return
	}
	sessionID, ok := httpx.SessionID(w, r)
	if !ok {
		return
	}
	req.SessionID, req.Creation = sessionID, nil
	resp, err := m.d.Sessions().Fork(r.Context(), platformHint(r), req)
	if err != nil {
		writeSessionError(w, "forking session", err)
		return
	}
	httpx.WriteJSON(w, map[string]string{"id": resp.ID})
}

// HandleSessionMove relocates a session to another directory on the same host.
func (m *Module) HandleSessionMove(w http.ResponseWriter, r *http.Request) {
	sessionAction(w, r, "moving session", func(ctx context.Context, plat, id string, req platforms.MoveSessionRequest) error {
		req.SessionID = id
		return m.d.Sessions().Move(ctx, plat, req)
	})
}

// A distinct mutation route makes older owners reject native-mode changes
// instead of interpreting an unknown field as an empty permission ruleset.
func (m *Module) HandleNativePermissionModeSet(w http.ResponseWriter, r *http.Request) {
	sessionAction(w, r, "setting native permission mode", func(ctx context.Context, plat, id string, req struct {
		Mode string `json:"mode"`
	}) error {
		return m.d.Sessions().SetPermissionRules(ctx, plat, platforms.SetPermissionRulesRequest{
			SessionID: id, NativeMode: &req.Mode,
		})
	})
}

func (m *Module) HandleBackgroundTasks(w http.ResponseWriter, r *http.Request) {
	m.d.WithSessionAdapter(w, r, func(w http.ResponseWriter, r *http.Request, id string, p platforms.Platform) {
		manager, ok := p.(platforms.BackgroundTaskManager)
		if !ok || !p.Capabilities().BackgroundTaskLifecycle {
			writeSessionError(w, "reading background tasks", platforms.ErrUnsupported)
			return
		}
		snapshot, err := manager.BackgroundTasks(r.Context(), id)
		if err != nil {
			writeSessionError(w, "reading background tasks", err)
			return
		}
		httpx.WriteJSON(w, snapshot)
	})
}

func (m *Module) HandleBackgroundLifecycle(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.SessionID(w, r)
	if !ok {
		return
	}
	var body struct {
		Lifecycle string `json:"lifecycle"`
	}
	if !httpx.ReadJSON(w, r, httpx.MaxRequestBody, &body) {
		return
	}
	err := m.d.Sessions().SetBackgroundLifecycle(r.Context(), platformHint(r), platforms.SetBackgroundLifecycleRequest{
		SessionID: id, TaskID: r.PathValue("taskID"), Lifecycle: body.Lifecycle,
	})
	if err != nil {
		writeSessionError(w, "classifying background task", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
