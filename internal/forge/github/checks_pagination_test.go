package github

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestChecks_LaterPageUnavailable(t *testing.T) {
	for _, endpoint := range []string{"status", "check-runs"} {
		for _, response := range []string{"rate-limit", "error", "not-found", "malformed", "empty"} {
			t.Run(endpoint+"/"+response, func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					if r.URL.Path != "/repos/o/r/commits/abc123/"+endpoint {
						w.WriteHeader(http.StatusNotFound)
						return
					}
					if r.URL.Query().Get("page") == "1" {
						if endpoint == "status" {
							_, _ = w.Write([]byte(`{"total_count":2,"statuses":[{"context":"first","state":"success"}]}`))
						} else {
							_, _ = w.Write([]byte(`{"total_count":2,"check_runs":[{"name":"first","status":"completed","conclusion":"success"}]}`))
						}
						return
					}
					switch response {
					case "rate-limit":
						w.WriteHeader(http.StatusTooManyRequests)
					case "error":
						w.WriteHeader(http.StatusInternalServerError)
					case "not-found":
						w.WriteHeader(http.StatusNotFound)
					case "malformed":
						_, _ = w.Write([]byte(`{broken`))
					case "empty":
						_, _ = w.Write([]byte(`{"total_count":2,"statuses":[],"check_runs":[]}`))
					}
				}))
				defer srv.Close()
				ci, rl, err := newTestClient(t, srv, "tok").Checks(context.Background(), "o/r", "abc123")
				if response == "rate-limit" {
					if err != nil || !rl.Limited || len(ci.Checks) != 0 {
						t.Fatalf("expected rate-limited result without partial checks: %+v, %+v, %v", ci, rl, err)
					}
				} else if err == nil {
					t.Fatal("expected error, not a settled partial result")
				}
			})
		}
	}
}
