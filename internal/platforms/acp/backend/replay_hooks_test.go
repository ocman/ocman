package acpbackend

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	"github.com/ocman/ocman/internal/providerprotocol"
)

func hookSession(t *testing.T, change func(*Agent)) (*backend, Options, *session) {
	t.Helper()
	opts := replayOptions(t)
	replay := *opts.Agent.Replay
	opts.Agent.Replay = &replay
	change(&opts.Agent)
	b, stop := testBackend(t, opts)
	t.Cleanup(stop)
	var created platforms.CreateSessionResponse
	call(t, b, http.MethodPost, "/sessions", `{}`, 200, &created)
	return b, opts, b.get(created.ID)
}

// Some agents load a session that is gone or open elsewhere without complaint.
func TestReplayCheckRefusesASessionBeforeItIsLoaded(t *testing.T) {
	held, gone := errors.New("held"), errors.New("gone")
	var refuse error
	b, opts, _ := hookSession(t, func(a *Agent) {
		a.Replay.Busy = func(err error) bool { return errors.Is(err, held) }
		a.Replay.Missing = func(err error) bool { return errors.Is(err, gone) }
		a.Replay.Check = func(root, id string) error {
			if id != fakeID || filepath.Base(root) != "home" {
				t.Errorf("checked %q in %q", id, root)
			}
			return refuse
		}
	})
	for err, status := range map[error]int{held: http.StatusConflict, gone: http.StatusUnprocessableEntity} {
		refuse = err
		call(t, b, http.MethodPost, replayPath+"/send", `{"Message":"hi"}`, status, nil)
	}
	if _, err := os.Stat(filepath.Join(opts.Dir, "load-servers")); !os.IsNotExist(err) {
		t.Fatalf("a refused session was loaded: %v", err)
	}
	refuse = nil
	sendReplay(t, b, `{"Message":"hi"}`, db.StatusDone)
}

func TestReplayEndKeepsLiveStateOutOfTheHistory(t *testing.T) {
	b, opts, s := hookSession(t, func(a *Agent) {
		a.Replay.End = func(p acp.SessionNotification) bool { return p.Update.AvailableCommandsUpdate != nil }
	})
	if err := os.WriteFile(filepath.Join(opts.Dir, "load-late"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	for turn := range 2 {
		sendReplay(t, b, `{"Message":"hi"}`, db.StatusDone)
		b.mu.Lock()
		latest := s.latest.id
		b.mu.Unlock()
		if want := acpexec.MessageID(fakeID, 2*turn+1); latest != want {
			t.Fatalf("turn %d ended at %q, want %q", turn, latest, want)
		}
	}
	if ids, _ := shownParts(t, b); !slices.Equal(ids, storedPartIDs(storedReplay(t, opts))) {
		t.Fatalf("shown %v", ids)
	}
}

func TestUpdatesBeforeThePromptAreNotPartOfTheTurn(t *testing.T) {
	b, _, s := replaySession(t)
	early := &turn{returned: make(chan struct{})}
	b.mu.Lock()
	s.turn, s.view = early, []messageView{{id: "user", role: "user"}}
	b.mu.Unlock()
	stale := acp.UpdateAgentMessageText("earlier failure")
	if err := b.replayUpdate(s, early, stale); err != nil || len(s.view) != 1 {
		t.Fatalf("view = %+v, %v", s.view, err)
	}
	b.mu.Lock()
	s.turn, s.view = nil, nil
	b.mu.Unlock()
}

func TestATurnTheAgentStoppedItselfIsAFailure(t *testing.T) {
	for _, tc := range []struct {
		prompt string
		enable bool
		want   db.SessionStatus
		reason string
	}{
		{"stopped", true, db.StatusError, "the model refused"},
		{"stopped silently", true, db.StatusError, ""},
		{"stopped", false, db.StatusInterrupted, ""},
	} {
		t.Run(tc.prompt, func(t *testing.T) {
			var got []string
			b, _, _ := hookSession(t, func(a *Agent) {
				a.CancelledIsFailure = tc.enable
				a.Failure = func(err error) string {
					var stopped *StoppedError
					if !errors.As(err, &stopped) || !strings.Contains(err.Error(), "stopped") {
						return "unexpected"
					}
					got = append(got, stopped.Message)
					return "failed"
				}
			})
			sendReplay(t, b, `{"Message":"`+tc.prompt+`"}`, tc.want)
			if !tc.enable {
				if got != nil {
					t.Fatalf("reported %q", got)
				}
				return
			}
			if !slices.Equal(got, []string{tc.reason}) {
				t.Fatalf("reason = %q, want %q", got, tc.reason)
			}
			if found := failures(replayedEvents(t, b)); len(found) != 1 || found[0].Message != "failed" {
				t.Fatalf("failures = %+v", found)
			}
		})
	}
}

func TestTheUsersOwnStopIsNotAFailure(t *testing.T) {
	b, _, _ := hookSession(t, func(a *Agent) { a.CancelledIsFailure = true })
	call(t, b, http.MethodPost, replayPath+"/send", `{"Message":"abort"}`, 204, nil)
	waitStatus(t, b, db.StatusBusy)
	call(t, b, http.MethodPost, replayPath+"/abort", `{}`, 204, nil)
	waitStatus(t, b, db.StatusInterrupted)
}

func TestConfigureReplacesTheModelOption(t *testing.T) {
	var got []string
	b, opts, _ := hookSession(t, func(a *Agent) {
		a.Configure = func(_ context.Context, _ *acpexec.Client, id, model string) error {
			got = append(got, id+" "+model)
			return nil
		}
	})
	sendReplay(t, b, `{"Message":"hi","Model":"m1"}`, db.StatusDone)
	if !slices.Equal(got, []string{fakeID + " m1"}) {
		t.Fatalf("configured %q", got)
	}
	if _, err := os.Stat(filepath.Join(opts.Dir, "models")); !os.IsNotExist(err) {
		t.Fatalf("the default option was set too: %v", err)
	}
}

func TestASignedOutAgentSaysHowToSignIn(t *testing.T) {
	opts := replayOptions(t)
	opts.Agent.Prepare = nil // the fake refuses every session without it
	opts.Agent.Failure = func(error) string { return "run the CLI to sign in" }
	b, stop := testBackend(t, opts)
	t.Cleanup(stop)
	check := func(path, body string) {
		t.Helper()
		var refused providerprotocol.Error
		call(t, b, http.MethodPost, path, body, http.StatusUnprocessableEntity, &refused)
		if !strings.Contains(refused.Message, "run the CLI to sign in") {
			t.Errorf("%s = %q", path, refused.Message)
		}
	}
	check("/sessions", `{}`)
	check(replayPath+"/claim", claimBody(t, opts.Dir, "hi"))
}
