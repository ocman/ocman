package forgejo

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ocman/ocman/internal/forge"
)

func TestChecks_ParsesCombinedStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got, want := r.URL.Path, "/api/v1/repos/o/r/commits/deadbeef/status"; got != want {
			t.Errorf("path: got %s want %s", got, want)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"state": "failure",
			"statuses": [
				{"status": "success", "context": "build", "target_url": "https://ci/build"},
				{"status": "failure", "context": "test", "target_url": "https://ci/test"}
			]
		}`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv, "tok")
	ci, _, err := c.Checks(context.Background(), "o/r", "deadbeef")
	if err != nil {
		t.Fatalf("Checks: %v", err)
	}
	if ci.State != forge.CIStateFailure {
		t.Errorf("state: got %q want failure", ci.State)
	}
	if len(ci.Checks) != 2 {
		t.Fatalf("expected 2 checks, got %d", len(ci.Checks))
	}
	if ci.Checks[0].Name != "build" || ci.Checks[0].State != forge.CIStateSuccess {
		t.Errorf("check 0 mapped wrong: %+v", ci.Checks[0])
	}
	if ci.Checks[1].State != forge.CIStateFailure {
		t.Errorf("check 1 mapped wrong: %+v", ci.Checks[1])
	}
}

func TestChecks_SkippedDeployDoesNotKeepSuccessfulPRPending(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		// Statuses returned for bouwbuddy PR #40.
		_, _ = w.Write([]byte(`{"state":"success","statuses":[
			{"status":"success","context":"Test and deploy / Tests (build) (pull_request)"},
			{"status":"success","context":"Test and deploy / Tests (integration) (pull_request)"},
			{"status":"skipped","context":"Test and deploy / Deploy rp501ssd (pull_request)"}
		]}`))
	}))
	defer srv.Close()

	ci, _, err := newTestClient(t, srv, "tok").Checks(context.Background(), "dries/bouwbuddy", "d7b89d74")
	if err != nil {
		t.Fatal(err)
	}
	if ci.State != forge.CIStateSuccess {
		t.Errorf("successful PR with skipped deploy: got %q, want success", ci.State)
	}
	if len(ci.Checks) != 3 {
		t.Fatalf("expected 3 checks, got %d", len(ci.Checks))
	}
	if ci.Checks[2].State != forge.CIStateSuccess {
		t.Errorf("skipped deploy: got %q, want success", ci.Checks[2].State)
	}
}

func TestChecks_NotFoundIsUnknown(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	c := newTestClient(t, srv, "tok")
	ci, _, err := c.Checks(context.Background(), "o/r", "deadbeef")
	if err != nil {
		t.Fatalf("Checks: %v", err)
	}
	if ci.State != forge.CIStateUnknown {
		t.Errorf("state: got %q want unknown", ci.State)
	}
}

func TestChecks_EmptySHASkipsFetch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("Checks should not call the API for an empty SHA (hit %s)", r.URL.Path)
	}))
	defer srv.Close()

	c := newTestClient(t, srv, "tok")
	ci, _, err := c.Checks(context.Background(), "o/r", "")
	if err != nil {
		t.Fatalf("Checks: %v", err)
	}
	if ci.State != forge.CIStateUnknown {
		t.Errorf("state: got %q want unknown", ci.State)
	}
}

func TestChecks_MalformedJSONErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"statuses": not-valid-json}`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv, "tok")
	if _, _, err := c.Checks(context.Background(), "o/r", "deadbeef"); err == nil {
		t.Fatalf("expected a decode error on malformed JSON")
	}
}

func TestFjStatusState(t *testing.T) {
	cases := map[string]forge.CIState{
		"success": forge.CIStateSuccess,
		"skipped": forge.CIStateSuccess,
		"warning": forge.CIStateSuccess,
		"pending": forge.CIStatePending,
		"running": forge.CIStatePending,
		"failure": forge.CIStateFailure,
		"error":   forge.CIStateFailure,
		"nope":    forge.CIStateUnknown,
		"":        forge.CIStateUnknown,
	}
	for in, want := range cases {
		if got := fjStatusState(in); got != want {
			t.Errorf("fjStatusState(%q) = %q, want %q", in, got, want)
		}
	}
}
