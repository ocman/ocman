package opencode

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestOpenCodeToolRuntimeChecksEffectiveWorkspaceAndReconnects(t *testing.T) {
	const expected = "http://127.0.0.1:8227/mcp"
	const directory = "/review workspace"
	for _, tc := range []struct {
		name, configURL, wantError string
		statuses                   []string
		reconnect                  bool
		calls                      []string
	}{
		{"wrong endpoint", "http://127.0.0.1:8229/mcp", "active", nil, true, []string{"GET /config"}},
		{"connected fallback", expected, "", []string{"connected"}, false, []string{"GET /config", "GET /mcp"}},
		{"offline fallback", expected, "web MCP fallback", []string{"failed"}, false, []string{"GET /config", "GET /mcp"}},
		{"cold workspace", expected, "", []string{"", "pending", "connected"}, true, []string{"GET /config", "GET /mcp", "GET /mcp", "GET /mcp"}},
		{"pending fallback", expected, "", []string{"pending", "connected"}, false, []string{"GET /config", "GET /mcp", "GET /mcp"}},
		{"startup fails", expected, "", []string{"pending", "failed", "connected"}, true, []string{"GET /config", "GET /mcp", "GET /mcp", "POST /mcp/ocman/connect", "GET /mcp"}},
		{"reconnect", expected, "", []string{"failed", "connected"}, true, []string{"GET /config", "GET /mcp", "POST /mcp/ocman/connect", "GET /mcp"}},
		{"still offline", expected, "did not reconnect", []string{"failed", "failed"}, true, []string{"GET /config", "GET /mcp", "POST /mcp/ocman/connect", "GET /mcp"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			var status string
			next := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if got := r.URL.Query().Get("directory"); got != directory {
					t.Errorf("directory = %q; want %q", got, directory)
				}
				calls = append(calls, r.Method+" "+r.URL.Path)
				switch r.URL.Path {
				case "/config":
					fmt.Fprintf(w, `{"mcp":{"ocman":{"url":%q,"codemode":false}}}`, tc.configURL)
				case "/mcp":
					if next < len(tc.statuses) {
						status = tc.statuses[next]
						next++
					}
					if status == "" {
						fmt.Fprint(w, `{}`)
					} else {
						fmt.Fprintf(w, `{"ocman":{"status":%q}}`, status)
					}
				case "/mcp/ocman/connect":
					if status == "" {
						http.NotFound(w, r) // The configured server hasn't registered yet.
						return
					}
					w.WriteHeader(http.StatusNoContent)
				default:
					http.NotFound(w, r)
				}
			}))
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			err := checkOpenCodeToolRuntime(ctx, srv.Client(), srv.URL, directory, expected, tc.reconnect)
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

func TestOpenCodeToolRuntimeWaitStopsOnCancellation(t *testing.T) {
	const expected = "http://127.0.0.1:8227/mcp"
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	transport := toolRuntimeTestTransport(func(req *http.Request) (*http.Response, error) {
		body := "{}"
		switch req.Method + " " + req.URL.Path {
		case "GET /config":
			body = fmt.Sprintf(`{"mcp":{"ocman":{"url":%q,"codemode":false}}}`, expected)
		case "GET /mcp":
			cancel()
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.Path)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	err := checkOpenCodeToolRuntime(ctx, &http.Client{Transport: transport}, "http://opencode.test", "/review", expected, true)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v; want context.Canceled", err)
	}
}

type toolRuntimeTestTransport func(*http.Request) (*http.Response, error)

func (t toolRuntimeTestTransport) RoundTrip(req *http.Request) (*http.Response, error) { return t(req) }
