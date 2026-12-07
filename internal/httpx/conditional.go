package httpx

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// WriteConditionalJSON compares against the freshly computed result, not a
// server cache. Errors and owner changes must never serve an older snapshot.
// Clients can keep the validator and body in memory, not in the HTTP cache.
func WriteConditionalJSON(w http.ResponseWriter, r *http.Request, data any) {
	body, err := json.Marshal(data)
	if err != nil {
		ServerError(w, "encoding conditional JSON", err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	// An empty Inbox costs less to send than an ETag round trip. Leave room
	// for both validator headers before opting in to conditional responses.
	if len(body) >= 192 {
		etag := fmt.Sprintf(`"%x"`, sha256.Sum256(body))
		w.Header().Set("ETag", etag)
		for _, value := range r.Header.Values("If-None-Match") {
			for tag := range strings.SplitSeq(value, ",") {
				if tag = strings.TrimSpace(tag); tag == "*" || strings.TrimPrefix(tag, "W/") == etag {
					w.WriteHeader(http.StatusNotModified)
					return
				}
			}
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", fmt.Sprint(len(body)))
	_, _ = w.Write(body)
}
