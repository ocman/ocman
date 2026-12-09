package httpx

import (
	"net/http"
	"path/filepath"
	"strings"
)

// InertFileCSP sandboxes a served file with every capability off: an opaque
// origin, no scripts or external subresources, whatever the iframe allows.
const InertFileCSP = "sandbox; default-src 'none'; style-src 'unsafe-inline'; img-src data: blob:; font-src data:; media-src data: blob:; form-action 'none'; base-uri 'none'; frame-ancestors 'self'"

// SetInertFileHeaders neutralises active content (SVG and HTML can carry
// script) and lets only the dashboard itself frame the file, replacing the
// global X-Frame-Options: DENY so HTML previews can render in an iframe.
func SetInertFileHeaders(w http.ResponseWriter) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", InertFileCSP)
	w.Header().Set("X-Frame-Options", "SAMEORIGIN")
}

// videoTypes are the containers browsers play in <video>. They are pinned
// because mime.TypeByExtension reads the host's mime.types, which minimal
// images lack, and players key off the type.
var videoTypes = map[string]string{
	".mp4":  "video/mp4",
	".m4v":  "video/mp4",
	".webm": "video/webm",
	".mov":  "video/quicktime",
	".ogv":  "video/ogg",
}

// VideoContentType returns the MIME type of a playable video file name, or
// "" when the extension is not a video container browsers play inline.
func VideoContentType(name string) string {
	return videoTypes[strings.ToLower(filepath.Ext(name))]
}

// FileDisposition reports whether a content type is one browsers render
// usefully in place ("inline") or should just download ("attachment").
func FileDisposition(ctype string) string {
	base, _, _ := strings.Cut(ctype, ";")
	base = strings.TrimSpace(base)
	switch {
	case strings.HasPrefix(base, "image/"),
		strings.HasPrefix(base, "video/"),
		strings.HasPrefix(base, "audio/"),
		strings.HasPrefix(base, "text/"),
		base == "application/pdf",
		base == "application/json":
		return "inline"
	}
	return "attachment"
}
