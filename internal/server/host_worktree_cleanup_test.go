package server

import (
	"path/filepath"
	"testing"

	"github.com/ocman/ocman/internal/testutil"
)

func TestHostTmuxSessionsUsesActualPathNotSessionName(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	testutil.WriteScript(t, filepath.Join(bin, "tmux"), "#!/bin/sh\nprintf 'unrelated-name\\t1\\t/repo/.worktrees/task\\n'\n")
	sessions, err := (&Server{}).hostTmuxSessions(t.Context())
	if err != nil || len(sessions) != 1 || sessions[0].Path != "/repo/.worktrees/task" {
		t.Fatalf("host tmux sessions lost actual checkout path: %+v %v", sessions, err)
	}
}

// No default tmux server means no sessions. Any other failure stays an error,
// because the caller is about to remove a checkout.
func TestHostTmuxSessionsWithoutAServer(t *testing.T) {
	for _, tc := range []struct {
		name, script string
		wantErr      bool
	}{
		{name: "never started", script: "echo 'error connecting to /tmp/tmux-1/default (No such file or directory)' >&2; exit 1"},
		{name: "stopped", script: "echo 'no server running on /tmp/tmux-1/default' >&2; exit 1"},
		{name: "refused", script: "echo 'error connecting to /tmp/tmux-1/default (Permission denied)' >&2; exit 1", wantErr: true},
		{name: "not installed", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bin := t.TempDir()
			t.Setenv("PATH", bin)
			if tc.script != "" {
				testutil.WriteScript(t, filepath.Join(bin, "tmux"), "#!/bin/sh\n"+tc.script+"\n")
			}
			srv, _ := newSessionsTestServer(t)
			sessions, err := srv.newLocalHost().TmuxSessions(t.Context())
			if (err != nil) != tc.wantErr || len(sessions) != 0 {
				t.Fatalf("sessions = %+v, %v", sessions, err)
			}
		})
	}
}
