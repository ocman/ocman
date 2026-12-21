package previews

import (
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"io"
	"net/http"

	"github.com/ocman/ocman/internal/httpx"
)

//go:embed import_image.js
var importImageScript string

var importImagePage = "<!doctype html><meta charset=utf-8><title>Import dropped image</title><script>" + importImageScript + "</script>"
var importImageScriptHash = sha256.Sum256([]byte(importImageScript))

// Only the sandboxed browser frame contacts the image host. The server sees
// its origin, not the source URL, which the parent passes as a URL fragment.
func (*Module) handleImportImage(w http.ResponseWriter, r *http.Request) {
	origin := r.URL.Query().Get("origin")
	u, ok := httpx.BrowserResourceURL(origin)
	if !ok || origin != u.Scheme+"://"+u.Host {
		http.Error(w, "image origin must be an HTTP(S) origin without credentials", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "SAMEORIGIN")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "sandbox allow-scripts; default-src 'none'; script-src 'sha256-"+
		base64.StdEncoding.EncodeToString(importImageScriptHash[:])+"'; connect-src "+origin+"; form-action 'none'; base-uri 'none'; frame-ancestors 'self'")
	_, _ = io.WriteString(w, importImagePage)
}
