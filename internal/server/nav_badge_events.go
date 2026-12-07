package server

import (
	"net/http"
	"strconv"
)

// Short frame because it is also a lease. An open but silent stream must not
// keep showing a stale badge for 40 seconds until the global watchdog notices.
func (s *Server) writeNavBadgeRevision(w http.ResponseWriter, rc *http.ResponseController) error {
	if s.stateDB == nil {
		return nil
	}
	revision, demanded := s.pluginsModule().NavBadgeRevision()
	if !demanded {
		return nil
	}
	frame := strconv.AppendUint([]byte("event: b\ndata: "), revision, 10)
	return writeSSE(w, rc, append(frame, '\n', '\n'))
}
