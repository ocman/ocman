package autoapprove

import (
	"net/http"
	"strconv"

	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/state"
)

func (m *Module) handleAutoApproveDefault(w http.ResponseWriter, r *http.Request) {
	if m.Store == nil {
		http.Error(w, "state database not available", http.StatusServiceUnavailable)
		return
	}
	switch r.Method {
	case http.MethodGet:
		enabled, err := m.Store.AutoApproveDefault(r.Context(), m.defaultEnabled())
		if err != nil {
			httpx.ServerError(w, "reading auto-approve default", err)
			return
		}
		httpx.WriteJSON(w, map[string]bool{"enabled": enabled})
	case http.MethodPost:
		var body struct {
			Enabled *bool `json:"enabled"`
		}
		if !httpx.ReadJSON(w, r, httpx.MaxRequestBody, &body) {
			return
		}
		if body.Enabled == nil {
			http.Error(w, "enabled is required", http.StatusBadRequest)
			return
		}
		unlock, err := m.Store.LockAutoApprove(r.Context())
		if err != nil {
			writeSettingError(w, "saving auto-approve default", err)
			return
		}
		err = m.Store.SetSetting(r.Context(), state.AutoApproveDefaultSettingKey, strconv.FormatBool(*body.Enabled))
		unlock()
		if err != nil {
			writeSettingError(w, "saving auto-approve default", err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}
