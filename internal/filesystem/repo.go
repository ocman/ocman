package filesystem

import (
	"context"
	"errors"
	"mime"
	"net/http"
	"os"
	"path"

	"github.com/ocman/ocman/internal/git"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/httpx"
)

func writeRepoFilesError(w http.ResponseWriter, err error, what string) {
	if errors.Is(err, git.ErrNotARepo) || errors.Is(err, git.ErrFileNotFound) {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	httpx.LogEntry(w).WithError(err).Warn(what + " failed")
	http.Error(w, what+" failed", http.StatusBadGateway)
}

// handleRepoFiles lists every non-ignored file of the repository
// containing `dir`, relative to its root (ignored ones too with
// `ignored=1`). Backs the Explore modal.
//
//	GET /api/git/files?dir=<abs>&remoteId=<id>[&ignored=1]
//	200 {"root": "/repo", "files": ["a.go", ...], "truncated": false}
//	404 not a repository
func (m *Module) handleRepoFiles(w http.ResponseWriter, r *http.Request) {
	dir, files, ok := m.Owner(w, r)
	if !ok {
		return
	}
	list, err := files.ListRepoFiles(r.Context(), dir, r.URL.Query().Get("ignored") == "1")
	if err != nil {
		writeRepoFilesError(w, err, "list files")
		return
	}
	httpx.WriteJSON(w, list)
}

// handleRepoFile returns one listed file (`path`, root-relative) of the
// repository containing `dir`. Unlisted paths are 404; ignored ones too
// unless `ignored=1`. Containment is the owner's: only listed files read.
//
//	GET /api/git/file?dir=<abs>&path=<rel>&remoteId=<id>[&ignored=1]
//	200 {"path": "a.go", "content": "...", "size": 12, "binary": false, "truncated": false}
func (m *Module) handleRepoFile(w http.ResponseWriter, r *http.Request) {
	dir, files, ok := m.Owner(w, r)
	if !ok {
		return
	}
	path := r.URL.Query().Get("path")
	if path == "" {
		http.Error(w, "path query parameter is required", http.StatusBadRequest)
		return
	}
	file, err := files.ReadRepoFile(r.Context(), dir, path, r.URL.Query().Get("ignored") == "1")
	if err != nil {
		writeRepoFilesError(w, err, "read file")
		return
	}
	httpx.WriteJSON(w, file)
}

// handleRepoDownload uses the same repository allowlist as the preview, but
// streams the complete original file from the owner.
func (m *Module) handleRepoDownload(w http.ResponseWriter, r *http.Request) {
	dir, files, ok := m.Owner(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	name := q.Get("path")
	if name == "" {
		http.Error(w, "path query parameter is required", http.StatusBadRequest)
		return
	}
	if remote, ok := files.(hostsvc.PublishedResources); ok {
		if err := remote.ServePublishedResource(w, r); err != nil {
			panic(http.ErrAbortHandler)
		}
		return
	}
	local, ok := files.(interface {
		OpenRepoFile(context.Context, string, string, bool) (*os.File, error)
	})
	if !ok {
		httpx.Unavailable(w, errors.New("owner cannot open repository files"), "repository downloads unavailable")
		return
	}
	f, err := local.OpenRepoFile(r.Context(), dir, name, q.Get("ignored") == "1")
	if err != nil {
		writeRepoFilesError(w, err, "open repository file")
		return
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		writeRepoFilesError(w, err, "stat repository file")
		return
	}
	if !info.Mode().IsRegular() {
		writeRepoFilesError(w, git.ErrFileNotFound, "open repository file")
		return
	}
	httpx.SetInertFileHeaders(w)
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(name)}))
	http.ServeContent(w, r, info.Name(), info.ModTime(), f)
}
