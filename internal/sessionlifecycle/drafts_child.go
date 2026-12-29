package sessionlifecycle

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessioncatalog"
	log "github.com/sirupsen/logrus"
)

// createChildDraft saves an empty draft linked to the session it was opened
// from. The link is display lineage only: it grants no permissions, and later
// metadata saves (including a machine switch) cannot change it.
func (m *Module) createChildDraft(w http.ResponseWriter, r *http.Request) {
	if !m.draftEnabled(w) {
		return
	}
	var req struct {
		Target
		ParentSessionID string `json:"parentSessionId"`
	}
	if !httpx.ReadJSON(w, r, httpx.MaxRequestBody, &req) || !req.Validate(w) || !req.NormalizeOwner(w) {
		return
	}
	if !sessioncatalog.IsID(req.ParentSessionID) {
		http.Error(w, "parentSessionId must be an Ocman session ID", http.StatusBadRequest)
		return
	}
	if m.d.InvestigationParent == nil || m.d.RecordDraftCreator == nil {
		http.Error(w, "session lineage unavailable", http.StatusServiceUnavailable)
		return
	}
	// Fail before saving: a draft for a disconnected machine could not start.
	if _, ok := m.d.Owner(w, req.Directory, req.RemoteID); !ok {
		return
	}
	httpx.AddLogFields(w, log.Fields{"parent_session_id": req.ParentSessionID, "platform": req.Platform})
	parent, err := m.d.InvestigationParent(r.Context(), req.ParentSessionID, req.Directory, nil)
	if err != nil || parent.Platform == "" || parent.SessionID == "" {
		httpx.LogEntry(w).WithContext(r.Context()).WithError(err).Warn("resolving child draft parent")
		if errors.Is(err, platforms.ErrPlatformUnreachable) || errors.Is(err, platforms.ErrRemoteOffline) {
			http.Error(w, "the parent session's machine or platform is unavailable; reconnect it and retry", http.StatusServiceUnavailable)
			return
		}
		http.Error(w, "parent session could not be resolved", http.StatusNotFound)
		return
	}
	metadata, err := json.Marshal(req.Target)
	if err != nil {
		httpx.ServerError(w, "encoding draft", err)
		return
	}
	store := draftStore{m.d.DB}
	id, err := store.create(r.Context(), metadata, parent)
	if err != nil {
		httpx.ServerError(w, "saving draft", err)
		return
	}
	draft, err := store.get(r.Context(), id)
	if err != nil {
		httpx.ServerError(w, "reading draft", err)
		return
	}
	m.draftChanged()
	httpx.WriteJSONStatus(w, http.StatusCreated, draft)
}
