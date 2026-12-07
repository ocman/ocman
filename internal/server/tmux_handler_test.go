package server

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
)

// The tmux routes are mounted from the module registry with the method
// check ahead of the localhost guard, as when routes.go registered them.
func TestTmuxRoutesMountedBehindGuards(t *testing.T) {
	mux, err := testServer(t).routes()
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		method, path, remote string
		want                 int
	}{
		{http.MethodPost, "/api/tmux/clients", "127.0.0.1:1", http.StatusMethodNotAllowed},
		{http.MethodPost, "/api/tmux/sessions", "192.0.2.1:1", http.StatusMethodNotAllowed},
		{http.MethodGet, "/api/tmux/switch", "127.0.0.1:1", http.StatusMethodNotAllowed},
		{http.MethodGet, "/api/tmux/launch-opencode", "127.0.0.1:1", http.StatusMethodNotAllowed},
		{http.MethodGet, "/api/tmux/clients", "192.0.2.1:1", http.StatusForbidden},
		{http.MethodGet, "/api/tmux/sessions", "192.0.2.1:1", http.StatusForbidden},
		{http.MethodPost, "/api/tmux/switch", "192.0.2.1:1", http.StatusForbidden},
		{http.MethodPost, "/api/tmux/launch-opencode", "192.0.2.1:1", http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.method+" "+tt.path+" from "+tt.remote, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, tt.path, bytes.NewBufferString(`{}`))
			req.RemoteAddr = tt.remote
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != tt.want {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tt.want, rec.Body.String())
			}
		})
	}

	// A cross-origin browser on loopback is refused too.
	req := httptest.NewRequest(http.MethodPost, "/api/tmux/launch-opencode", bytes.NewBufferString(`{}`))
	req.RemoteAddr = "127.0.0.1:1"
	req.Header.Set("Origin", "https://evil.example")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-origin status = %d, want 403", rec.Code)
	}
}
