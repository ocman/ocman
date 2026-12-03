package relay

import "net/http"

// handleShareLimits reports the current append limits, so a writer can check
// a whole batch before uploading any of it.
func (s *Server) handleShareLimits(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, struct {
		MaxChunkBytes int64 `json:"maxChunkBytes"`
		MaxChunks     int   `json:"maxChunks"`
	}{s.cfg.MaxChunkBytes, s.cfg.MaxChunks})
}
