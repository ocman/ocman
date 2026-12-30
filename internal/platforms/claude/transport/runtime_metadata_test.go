package claudecode

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

func TestRuntimeChildIdentityFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		name      string
		status    int
		duplicate bool
		cancel    bool
		want      error
	}{
		{name: "missing", status: http.StatusOK, want: platforms.ErrNotFound},
		{name: "failed owner", status: http.StatusServiceUnavailable, want: platforms.ErrPlatformUnreachable},
		{name: "ambiguous owner", status: http.StatusOK, duplicate: true, want: platforms.ErrBusy},
		{name: "cancelled", status: http.StatusOK, cancel: true, want: context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &claudeProjects{roots: map[string]*claudeProject{}}
			for _, root := range []string{"one", "two"} {
				a, _ := reloadTestAdapter(t, func(w http.ResponseWriter, _ *http.Request) {
					if tc.status != http.StatusOK {
						w.WriteHeader(tc.status)
						return
					}
					rows := []db.Session{}
					if tc.duplicate {
						rows = append(rows, db.Session{ID: "agent-child", ParentID: "root", Directory: "/repo"})
					}
					_ = json.NewEncoder(w).Encode(rows)
				})
				p.roots[root] = &claudeProject{watched: watched{adapter: a}}
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.cancel {
				cancel()
			}
			row, err := p.runtimeSession(ctx, "agent-child")
			if !errors.Is(err, tc.want) || row != nil || len(p.sessions) != 0 {
				t.Fatalf("unverified runtime identity: %+v %v", row, err)
			}
		})
	}
}

// Supervisors share the ownership file, so all of them list a session that has
// not started yet. The recorded project decides which one owns it.
func TestRuntimeSessionResolvesSharedListingByRecordedOwner(t *testing.T) {
	const id = "fresh"
	for _, tc := range []struct {
		name     string
		recorded string
		want     error
	}{
		{name: "recorded owner", recorded: "/two"},
		{name: "owner not attached", recorded: "/stopped", want: platforms.ErrBusy},
	} {
		t.Run(tc.name, func(t *testing.T) {
			statePath := filepath.Join(t.TempDir(), "claude-sessions.json")
			raw, _ := json.Marshal(map[string]any{id: map[string]any{"directory": "/worktree", "projectRoot": tc.recorded}})
			if err := os.WriteFile(statePath, raw, 0o600); err != nil {
				t.Fatal(err)
			}
			c := &claudeProjects{statePath: statePath, roots: map[string]*claudeProject{}}
			for _, root := range []string{"/one", "/two", "/three"} {
				a, _ := reloadTestAdapter(t, func(w http.ResponseWriter, _ *http.Request) {
					_ = json.NewEncoder(w).Encode([]db.Session{{ID: id, Title: root, Directory: "/worktree"}})
				})
				c.roots[root] = &claudeProject{watched: watched{adapter: a}}
			}
			row, err := c.runtimeSession(t.Context(), id)
			if tc.want != nil {
				if !errors.Is(err, tc.want) || row != nil || len(c.sessions) != 0 {
					t.Fatalf("session bound without its owner: %+v %v", row, err)
				}
				return
			}
			if err != nil || row == nil || row.Title != tc.recorded {
				t.Fatalf("runtime session = %+v, %v; want the row from %s", row, err, tc.recorded)
			}
			if c.sessions[id] != c.roots[tc.recorded].adapter {
				t.Fatal("session was not bound to its recorded owner")
			}
		})
	}
}
