package opencode

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestOpenCodeToolRuntimeChecksEffectiveWorkspaceAndReconnects(t *testing.T) {
	const expected = "http://127.0.0.1:8227/mcp"
	const directory = "/review workspace"
	for _, tc := range []struct {
		name, configURL, status, wantError string
		recover, reconnect                 bool
		calls                              []string
	}{
		{"wrong endpoint", "http://127.0.0.1:8229/mcp", "failed", "active", false, true, []string{"GET /config"}},
		{"connected fallback", expected, "connected", "", false, false, []string{"GET /config", "GET /mcp"}},
		{"offline fallback", expected, "failed", "web MCP fallback", false, false, []string{"GET /config", "GET /mcp"}},
		{"reconnect", expected, "failed", "", true, true, []string{"GET /config", "GET /mcp", "POST /mcp/ocman/connect", "GET /mcp"}},
		{"still offline", expected, "failed", "did not reconnect", false, true, []string{"GET /config", "GET /mcp", "POST /mcp/ocman/connect", "GET /mcp"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			status := tc.status
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if got := r.URL.Query().Get("directory"); got != directory {
					t.Errorf("directory = %q; want %q", got, directory)
				}
				calls = append(calls, r.Method+" "+r.URL.Path)
				switch r.URL.Path {
				case "/config":
					fmt.Fprintf(w, `{"mcp":{"ocman":{"url":%q,"codemode":false}}}`, tc.configURL)
				case "/mcp":
					fmt.Fprintf(w, `{"ocman":{"status":%q}}`, status)
				case "/mcp/ocman/connect":
					if tc.recover {
						status = "connected"
					}
					w.WriteHeader(http.StatusNoContent)
				default:
					http.NotFound(w, r)
				}
			}))
			err := checkOpenCodeToolRuntime(t.Context(), srv.Client(), srv.URL, directory, expected, tc.reconnect)
			srv.Close()
			if (tc.wantError == "" && err != nil) || (tc.wantError != "" && (err == nil || !strings.Contains(err.Error(), tc.wantError))) {
				t.Fatalf("error = %v; want %q", err, tc.wantError)
			}
			if !reflect.DeepEqual(calls, tc.calls) {
				t.Fatalf("calls = %v; want %v", calls, tc.calls)
			}
		})
	}
}
