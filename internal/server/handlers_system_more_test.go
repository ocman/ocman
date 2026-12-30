package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func getJSON[T any](t *testing.T, h http.HandlerFunc, target string) T {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	rr := httptest.NewRecorder()
	h(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET %s: got %d, want 200: %s", target, rr.Code, rr.Body.String())
	}
	var out T
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatalf("GET %s: invalid JSON: %v (%s)", target, err, rr.Body.String())
	}
	return out
}

// --- handlers_system.go ---

func TestHandleDebugLog(t *testing.T) {
	srv := testServer(t)
	tests := []struct {
		name      string
		body      string
		userAgent string
		wantCode  int
	}{
		{"malformed json", "{", "", http.StatusBadRequest},
		{"error level", `{"level":"error","message":"boom"}`, "", http.StatusNoContent},
		{"warn level", `{"level":"warn","message":"careful"}`, "", http.StatusNoContent},
		{"warning alias", `{"level":"WARNING","message":"careful"}`, "", http.StatusNoContent},
		{"debug level", `{"level":" Debug ","message":"noisy"}`, "", http.StatusNoContent},
		{"unknown level falls back to info", `{"level":"trace","message":"hm"}`, "", http.StatusNoContent},
		{"empty level", `{"message":"hm"}`, "", http.StatusNoContent},
		{"with data and user agent", `{"level":"info","message":"hm","data":{"a":1}}`, "ocman-test/1.0", http.StatusNoContent},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/debug/log", strings.NewReader(tt.body))
			if tt.userAgent != "" {
				req.Header.Set("User-Agent", tt.userAgent)
			}
			rr := httptest.NewRecorder()
			srv.handleDebugLog(rr, req)
			if rr.Code != tt.wantCode {
				t.Fatalf("got %d, want %d: %s", rr.Code, tt.wantCode, rr.Body.String())
			}
		})
	}
}

// /api/debug/log is POST-only and localhost-only.
func TestDebugLogRoute_MethodAndLocalhostEnforcement(t *testing.T) {
	srv := testServer(t)
	tests := []struct {
		name       string
		method     string
		remoteAddr string
		origin     string
		wantCode   int
	}{
		{"post from loopback", http.MethodPost, "127.0.0.1:1234", "", http.StatusNoContent},
		{"get rejected", http.MethodGet, "127.0.0.1:1234", "", http.StatusMethodNotAllowed},
		{"remote peer rejected", http.MethodPost, "10.1.2.3:1234", "", http.StatusForbidden},
		{"foreign origin rejected", http.MethodPost, "127.0.0.1:1234", "https://evil.example", http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, "/api/debug/log", strings.NewReader(`{"message":"hi"}`))
			req.RemoteAddr = tt.remoteAddr
			req.Host = "localhost:8228"
			if tt.origin != "" {
				req.Header.Set("Origin", tt.origin)
			}
			rr := httptest.NewRecorder()
			serveRoutes(t, srv, rr, req)
			if rr.Code != tt.wantCode {
				t.Fatalf("got %d, want %d: %s", rr.Code, tt.wantCode, rr.Body.String())
			}
		})
	}
}

// A signed-in phone or tablet has no reachable devtools, so its errors must
// arrive too. An anonymous network client still cannot fill the log.
func TestDebugLogAcceptsSignedInNetworkBrowsers(t *testing.T) {
	srv := testServer(t)
	srv.auth = newTestAuth(t, "hunter2")
	for _, tt := range []struct {
		name, site string
		cookie     bool
		wantCode   int
	}{
		{"signed in", "same-origin", true, http.StatusNoContent},
		{"anonymous", "same-origin", false, http.StatusForbidden},
		{"signed in, cross-site", "cross-site", true, http.StatusForbidden},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/debug/log", strings.NewReader(`{"message":"hi"}`))
			req.RemoteAddr = "192.168.1.20:1234"
			req.Host = "192.168.1.5:8228"
			req.Header.Set("Origin", "http://192.168.1.5:8228")
			req.Header.Set("Sec-Fetch-Site", tt.site)
			if tt.cookie {
				req.AddCookie(&http.Cookie{Name: authCookieName, Value: srv.auth.signToken(time.Now().Add(time.Hour))})
			}
			rr := httptest.NewRecorder()
			serveRoutes(t, srv, rr, req)
			if rr.Code != tt.wantCode {
				t.Fatalf("got %d, want %d: %s", rr.Code, tt.wantCode, rr.Body.String())
			}
		})
	}
}
