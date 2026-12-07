package github

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ocman/ocman/internal/forge"
)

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

func TestGhStatusState(t *testing.T) {
	cases := map[string]forge.CIState{
		"success": forge.CIStateSuccess,
		"pending": forge.CIStatePending,
		"failure": forge.CIStateFailure,
		"error":   forge.CIStateFailure,
		"weird":   forge.CIStateUnknown,
		"":        forge.CIStateUnknown,
	}
	for in, want := range cases {
		if got := ghStatusState(in); got != want {
			t.Errorf("ghStatusState(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestGhCheckRunState(t *testing.T) {
	type in struct{ status, conclusion string }
	cases := map[in]forge.CIState{
		{"queued", ""}:                   forge.CIStatePending,
		{"in_progress", ""}:              forge.CIStatePending,
		{"completed", "success"}:         forge.CIStateSuccess,
		{"completed", "neutral"}:         forge.CIStateSuccess,
		{"completed", "skipped"}:         forge.CIStateSuccess,
		{"completed", "failure"}:         forge.CIStateFailure,
		{"completed", "timed_out"}:       forge.CIStateFailure,
		{"completed", "cancelled"}:       forge.CIStateFailure,
		{"completed", "action_required"}: forge.CIStateFailure,
		{"completed", "stale"}:           forge.CIStateFailure,
		{"completed", "mystery"}:         forge.CIStateUnknown,
	}
	for k, want := range cases {
		if got := ghCheckRunState(k.status, k.conclusion); got != want {
			t.Errorf("ghCheckRunState(%q,%q) = %q, want %q", k.status, k.conclusion, got, want)
		}
	}
}
