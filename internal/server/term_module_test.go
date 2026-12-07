package server

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
)

// The terminal routes are mounted from the module registry behind the
// localhost guard: a non-loopback peer or a cross-origin browser never
// reaches validation, owner resolution or the upgrade.
func TestTermRoutesMountedBehindGuards(t *testing.T) {
	mux, err := testServer(t).routes()
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		method, path, remote, origin string
	}{
		{http.MethodGet, "/api/term/ws?dir=/repo", "192.0.2.1:1", ""},
		{http.MethodGet, "/api/term/windows?dir=/repo", "192.0.2.1:1", ""},
		{http.MethodPost, "/api/term/windows", "192.0.2.1:1", ""},
		{http.MethodDelete, "/api/term/windows", "192.0.2.1:1", ""},
		{http.MethodGet, "/api/term/ws?dir=/repo", "127.0.0.1:1", "https://evil.example"},
		{http.MethodPost, "/api/term/windows", "127.0.0.1:1", "https://evil.example"},
	}
	for _, tt := range tests {
		t.Run(tt.method+" "+tt.path+" from "+tt.remote+" "+tt.origin, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, tt.path, bytes.NewBufferString(`{"dir":"/repo"}`))
			req.RemoteAddr = tt.remote
			if tt.origin != "" {
				req.Header.Set("Origin", tt.origin)
			}
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestTermRoutesRequireAuthOnLoopback(t *testing.T) {
	s := testServer(t)
	s.auth = newTestAuth(t, "pw")
	mux, err := s.routes()
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/term/windows?dir=/repo", "/api/term/ws?dir=/repo"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.RemoteAddr = "127.0.0.1:12345"
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s: status = %d, want 403: %s", path, rec.Code, rec.Body.String())
		}
	}
}
