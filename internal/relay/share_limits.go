package relay

import "net/http"

func (s *Server) handleShareLimits(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, struct {
		MaxChunkBytes int64 `json:"maxChunkBytes"`
		MaxChunks     int   `json:"maxChunks"`
	}{s.cfg.MaxChunkBytes, s.cfg.MaxChunks})
}
