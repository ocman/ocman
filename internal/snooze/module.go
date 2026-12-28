// Package snooze owns conversation snoozing and the deadline wake-up worker.
// Archive persistence remains in state, shared with manual and auto-archive.
package snooze

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/state"
	log "github.com/sirupsen/logrus"
)

type Deps struct {
	Store *state.DB
	// Validate resolves the session's platform and writes any rejection.
	Validate  func(http.ResponseWriter, *http.Request, string, string) (string, bool)
	Broadcast func(string, []byte)
	// Supersede holds off state a new snooze replaces, such as an archive waiting
	// for the turn to end, until the returned func runs, which drops that state
	// if the snooze was saved.
	Supersede func(platform, sessionID string) func(saved bool)
}

// ErrNotFuture rejects a deadline that has already passed.
var ErrNotFuture = errors.New("snooze time must be in the future")

// Module has no mutable state; routes and workers share its durable store.
type Module struct{ d Deps }

var _ module.Module = (*Module)(nil)
var _ module.Runner = (*Module)(nil)

func NewModule(d Deps) *Module { return &Module{d: d} }
func (*Module) Name() string   { return "snooze" }

func (m *Module) Routes(r module.Router) {
	r.Handle("POST /api/session/snooze", m.handleSnooze)
}

func (m *Module) handleSnooze(w http.ResponseWriter, r *http.Request) {
	if m.d.Store == nil {
		http.Error(w, "snooze unavailable", http.StatusServiceUnavailable)
		return
	}
	var req struct {
		Platform  string `json:"platform"`
		SessionID string `json:"sessionId"`
		Until     int64  `json:"until"`
	}
	if !httpx.ReadJSON(w, r, httpx.MaxRequestBody, &req) {
		return
	}
	if req.Until <= time.Now().UnixMilli() {
		http.Error(w, ErrNotFuture.Error(), http.StatusBadRequest)
		return
	}
	platform, ok := m.d.Validate(w, r, req.SessionID, req.Platform)
	if !ok {
		return
	}
	err := m.Snooze(r.Context(), platform, req.SessionID, req.Until)
	if errors.Is(err, ErrNotFuture) { // it passed while the session was validated
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err != nil {
		httpx.ServerError(w, "snoozing session", err)
		return
	}
	httpx.WriteJSON(w, map[string]bool{"ok": true})
}

// Snooze is the mutation behind the HTTP route and the MCP sessions tool.
// platform and sessionID are the key the session's user state is stored under,
// and until is in Unix milliseconds.
func (m *Module) Snooze(ctx context.Context, platform, sessionID string, until int64) error {
	if m.d.Store == nil {
		return errors.New("snooze unavailable")
	}
	if until <= time.Now().UnixMilli() {
		return ErrNotFuture
	}
	saved := false
	if m.d.Supersede != nil {
		done := m.d.Supersede(platform, sessionID)
		defer func() { done(saved) }()
	}
	if err := m.d.Store.SnoozeSession(ctx, platform, sessionID, until); err != nil {
		return err
	}
	saved = true
	m.broadcast(platform, sessionID, until)
	return nil
}

func (m *Module) broadcast(platform, sessionID string, until int64) {
	payload, _ := json.Marshal(map[string]any{
		"sessionID": sessionID, "platform": platform,
		"patch": map[string]any{"archived": until > 0, "snoozedUntil": until},
	})
	m.d.Broadcast("ocman.session.changed", payload)
}

func (m *Module) Run(ctx context.Context) {
	m.run(ctx, time.Minute)
}

func (m *Module) run(ctx context.Context, interval time.Duration) {
	if m.d.Store == nil {
		return
	}
	module.Every(ctx, "snooze", interval, func(ctx context.Context) {
		if ctx.Err() == nil {
			m.wake(ctx)
		}
	})
}

func (m *Module) wake(ctx context.Context) {
	keys, err := m.d.Store.WakeSnoozedSessions(ctx, time.Now().UnixMilli())
	if err != nil {
		if ctx.Err() == nil {
			module.ReportError(ctx, err)
			log.WithError(err).Error("waking snoozed sessions")
		}
		return
	}
	for _, key := range keys {
		m.broadcast(key.Platform, key.SessionID, 0)
	}
	_ = module.ReportProgress(ctx, module.Progress{Phase: "Waking snoozed sessions", Counters: map[string]int64{"woken": int64(len(keys))}})
}
