package server

import (
	"errors"
	"net/http"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/platforms"
)

func (s *Server) handleSessionSkillFiles(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	req := hostsvc.SkillFilesRequest{Name: q.Get("name"), Path: q.Get("path")}
	if req.Name == "" {
		http.Error(w, "skill name is required", http.StatusBadRequest)
		return
	}
	if remoteID, _ := platforms.SplitPlatformID(q.Get("platform")); remoteID != "" {
		if _, ok := s.resolveOwner(w, "", remoteID); !ok {
			return
		}
	}
	s.withSessionAdapter(w, r, func(w http.ResponseWriter, r *http.Request, id string, adapter platforms.Platform) {
		var result *hostsvc.SkillFilesResult
		var err error
		if remoteID, _ := platforms.SplitPlatformID(string(adapter.ID())); remoteID != "" {
			reader, ok := adapter.(hostsvc.SkillFilesReader)
			if !ok {
				httpx.WritePlatformError(w, "browsing skill files", platforms.ErrUnsupported)
				return
			}
			result, err = reader.SkillFiles(r.Context(), id, req)
		} else {
			result, err = hostsvc.BrowseSessionSkill(r.Context(), s.router().Local(), adapter, id, req)
		}
		if errors.Is(err, platforms.ErrNotFound) {
			http.Error(w, "Skill or file is no longer available.", http.StatusNotFound)
			return
		}
		if err != nil {
			httpx.WritePlatformError(w, "browsing skill files", err)
			return
		}
		httpx.WriteJSON(w, result)
	})
}
