package acpbackend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/providerprotocol"
)

// cliTurn stores a turn as the agent's own CLI would.
func cliTurn(t *testing.T, opts Options, prompt string) {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(opts.Dir, "stored.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for _, line := range [][2]string{{"user", prompt}, {"agent", "answer to " + prompt}} {
		if _, err := fmt.Fprintf(f, `{"sessionUpdate":"%s_message_chunk","content":{"type":"text","text":%q}}`+"\n", line[0], line[1]); err != nil {
			t.Fatal(err)
		}
	}
}

func claimBody(t *testing.T, dir, message string) string {
	t.Helper()
	body, err := json.Marshal(providerprotocol.ClaimRequest{Directory: dir, Message: platforms.SendMessageRequest{SessionID: fakeID, Message: message}})
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// cliSession is a backend next to a session started in the agent's CLI.
func cliSession(t *testing.T) (*backend, Options) {
	t.Helper()
	opts := replayOptions(t)
	cliTurn(t, opts, "one")
	b, stop := testBackend(t, opts)
	t.Cleanup(stop)
	return b, opts
}

func checkUnclaimed(t *testing.T, b *backend, opts Options) {
	t.Helper()
	if err := os.MkdirAll(b.bindings, 0700); err != nil { // a test may have removed it
		t.Fatal(err)
	}
	files, err := filepath.Glob(filepath.Join(b.bindings, "*.json"))
	if err != nil || len(files) != 0 || b.get(fakeID) != nil || b.sup.Active(fakeID) {
		t.Fatalf("a refused session was claimed: %v, %v", files, err)
	}
	if managed, err := ManagedSession(opts.StateDir, opts.Root, fakeID); err != nil || managed {
		t.Fatalf("managed = %v, %v", managed, err)
	}
}

func TestClaimContinuesACLISessionWithStoredIDs(t *testing.T) {
	b, opts := cliSession(t)
	call(t, b, http.MethodPost, replayPath+"/send", `{"Message":"two"}`, 404, nil)
	checkUnclaimed(t, b, opts)

	call(t, b, http.MethodPost, replayPath+"/claim", claimBody(t, opts.Dir, "two"), 204, nil)
	waitStatus(t, b, db.StatusDone)
	if locked(opts) {
		t.Fatal("the session is still open after its turn")
	}
	shown := func(from int) {
		t.Helper()
		var want []string
		for _, id := range storedPartIDs(storedReplay(t, opts)) {
			var message int
			if _, err := fmt.Sscanf(strings.TrimPrefix(id, fakeID), ":acp:%d:", &message); err != nil {
				t.Fatal(err)
			}
			if message >= from {
				want = append(want, id)
			}
		}
		if ids, _ := shownParts(t, b); len(want) == 0 || !slices.Equal(ids, want) {
			t.Fatalf("shown %q, stored %q", ids, want)
		}
	}
	shown(2)
	rows, err := ManagedSessions("replayer", opts.StateDir, opts.Root)
	if err != nil || len(rows) != 1 || rows[0].Directory != opts.Dir || rows[0].TimeCreated != 1000 {
		t.Fatalf("record = %+v, %v; want the session's directory and start", rows, err)
	}

	// The user goes back to the CLI before and after ingestion caught up.
	cliTurn(t, opts, "three")
	sendReplay(t, b, `{"Message":"four"}`, db.StatusDone)
	confirmReplay(t, b, storedReplay(t, opts))
	if !b.canAck(b.get(fakeID)) {
		t.Fatal("stored turns are still retained")
	}
	cliTurn(t, opts, "five")
	// A claim of a session Ocman already continues is an ordinary send.
	call(t, b, http.MethodPost, replayPath+"/claim", claimBody(t, "/elsewhere", "six"), 204, nil)
	waitStatus(t, b, db.StatusDone)
	shown(10)
	if last := b.lifecycle(b.get(fakeID)).LatestMessageID; last != fakeID+":acp:11" {
		t.Fatalf("latest message = %q", last)
	}
}

func TestClaimSurvivesASupervisorRestart(t *testing.T) {
	opts := replayOptions(t)
	cliTurn(t, opts, "one")
	b, stop := testBackend(t, opts)
	call(t, b, http.MethodPost, replayPath+"/claim", claimBody(t, opts.Dir, "two"), 204, nil)
	waitStatus(t, b, db.StatusDone)
	stop()
	b, stop = testBackend(t, opts)
	defer stop()
	sendReplay(t, b, `{"Message":"three"}`, db.StatusDone)
	if ids, _ := shownParts(t, b); len(ids) == 0 || ids[0] != fakeID+":acp:4:text" {
		t.Fatalf("shown %q", ids)
	}
}

func TestRefusedClaimLeavesNoRecord(t *testing.T) {
	file := func(name, content string) func(*testing.T, Options) string {
		return func(t *testing.T, opts Options) string {
			t.Helper()
			if err := os.WriteFile(filepath.Join(opts.Dir, name), []byte(content), 0600); err != nil {
				t.Fatal(err)
			}
			return opts.Dir
		}
	}
	for name, test := range map[string]struct {
		prepare func(*testing.T, Options) (dir string)
		status  int
		want    string
	}{
		"open elsewhere":  {file("lock", "other"), 409, "this session is open in another Replayer program; close it there and try again"},
		"deleted session": {file("missing", ""), 422, "this session no longer exists in Replayer"},
		"failed load":     {file("load-fails", ""), 422, "Replayer could not open this session (error -32603)"},
		"missing directory": {func(_ *testing.T, opts Options) string { return filepath.Join(opts.Dir, "gone") }, 422,
			"gone is not available"},
		"file as directory": {func(t *testing.T, opts Options) string {
			return filepath.Join(file("plain", "")(t, opts), "plain")
		}, 422, "plain is not available"},
		"relative directory": {func(*testing.T, Options) string { return "work" }, 400, "must be absolute"},
		"record not confirmed": {func(t *testing.T, opts Options) string {
			sync := syncDirectory
			syncDirectory = func(string) error { return errors.New("not synced") }
			t.Cleanup(func() { syncDirectory = sync })
			return opts.Dir
		}, 500, "recording Replayer session"},
		"record not written": {func(t *testing.T, opts Options) string {
			dir, err := bindingDirectory(opts.StateDir, opts.Root)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.RemoveAll(dir); err != nil {
				t.Fatal(err)
			}
			return opts.Dir
		}, 500, "recording Replayer session"},
	} {
		t.Run(name, func(t *testing.T) {
			b, opts := cliSession(t)
			dir := test.prepare(t, opts)
			var failure providerprotocol.Error
			call(t, b, http.MethodPost, replayPath+"/claim", claimBody(t, dir, "two"), test.status, &failure)
			if !strings.Contains(failure.Message, test.want) {
				t.Fatalf("message = %q, want %q", failure.Message, test.want)
			}
			checkUnclaimed(t, b, opts)
			if held, err := os.ReadFile(filepath.Join(opts.Dir, "lock")); err == nil && string(held) != "other" {
				t.Fatal("a refused claim kept the session open")
			}
			if name != "open elsewhere" {
				return
			}
			// Closing it in the other program is all it takes.
			if err := os.Remove(filepath.Join(opts.Dir, "lock")); err != nil {
				t.Fatal(err)
			}
			call(t, b, http.MethodPost, replayPath+"/claim", claimBody(t, dir, "two"), 204, nil)
			waitStatus(t, b, db.StatusDone)
		})
	}
}

// Another program can open the session while the claim is being written down.
func TestAClaimIsUndoneWhenTheSessionOpensElsewhereMeanwhile(t *testing.T) {
	elsewhere, open := errors.New("elsewhere"), false
	opts := replayOptions(t)
	cliTurn(t, opts, "one")
	replay := *opts.Agent.Replay
	replay.Busy = func(err error) bool { return errors.Is(err, elsewhere) }
	replay.Recheck = func(string, string, int) error {
		if open {
			return elsewhere
		}
		return nil
	}
	opts.Agent.Replay = &replay
	b, stop := testBackend(t, opts)
	defer stop()
	sync := syncDirectory
	t.Cleanup(func() { syncDirectory = sync })
	syncDirectory = func(path string) error {
		open = true
		return sync(path)
	}
	stored := len(storedPartIDs(storedReplay(t, opts)))
	call(t, b, http.MethodPost, replayPath+"/claim", claimBody(t, opts.Dir, "two"), http.StatusConflict, nil)
	checkUnclaimed(t, b, opts)
	if !open || locked(opts) || len(storedPartIDs(storedReplay(t, opts))) != stored {
		t.Fatal("the refused claim was sent or holds the session")
	}
	open, syncDirectory = false, sync
	call(t, b, http.MethodPost, replayPath+"/claim", claimBody(t, opts.Dir, "two"), 204, nil)
	waitStatus(t, b, db.StatusDone)
}

func TestInterruptedClaimLeavesNoRecord(t *testing.T) {
	b, opts := cliSession(t)
	waits := filepath.Join(opts.Dir, "load-waits")
	if err := os.WriteFile(waits, nil, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req := providerprotocol.ClaimRequest{Directory: opts.Dir, Message: platforms.SendMessageRequest{Message: "two"}}
	done := make(chan error, 1)
	go func() { done <- b.claim(ctx, fakeID, req) }()
	eventually(t, "the load", func() bool { _, err := os.Stat(filepath.Join(opts.Dir, "waiting")); return err == nil })
	call(t, b, http.MethodPost, replayPath+"/claim", claimBody(t, opts.Dir, "two"), 409, nil)
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("claim = %v", err)
	}
	checkUnclaimed(t, b, opts)
}

func TestClaimRefusedByADrainLeavesNoRecord(t *testing.T) {
	b, opts := cliSession(t)
	waits := filepath.Join(opts.Dir, "load-waits")
	if err := os.WriteFile(waits, nil, 0600); err != nil {
		t.Fatal(err)
	}
	refused := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, replayPath+"/claim", strings.NewReader(claimBody(t, opts.Dir, "two")))
	done := make(chan struct{})
	go func() { defer close(done); b.serveHTTP(refused, req) }()
	eventually(t, "the load", func() bool { _, err := os.Stat(filepath.Join(opts.Dir, "waiting")); return err == nil })
	var state providerprotocol.DrainState
	call(t, b, http.MethodPost, "/drain", "", 200, &state)
	if state.Idle {
		t.Fatal("the claim was not admitted before the drain")
	}
	if err := os.Remove(waits); err != nil {
		t.Fatal(err)
	}
	<-done
	if refused.Code != http.StatusConflict || !strings.Contains(refused.Body.String(), "draining") {
		t.Fatalf("claim = %d %s", refused.Code, refused.Body)
	}
	checkUnclaimed(t, b, opts)
	if locked(opts) {
		t.Fatal("a refused claim kept the session open")
	}
}

func TestClaimRejectsMalformedRequests(t *testing.T) {
	b, opts := cliSession(t)
	call(t, b, http.MethodPost, replayPath+"/claim", `{`, 400, nil)
	call(t, b, http.MethodPost, "/sessions/not-a-uuid/claim", claimBody(t, opts.Dir, "two"), 501, nil)
	checkUnclaimed(t, b, opts)
}

// A continued session whose directory went away is not run somewhere else.
func TestReplaySendNeedsTheSessionsDirectory(t *testing.T) {
	b, _, s := replaySession(t)
	s.dir = filepath.Join(s.dir, "gone")
	call(t, b, http.MethodPost, replayPath+"/send", `{"Message":"hello"}`, 422, nil)
}

func TestAgentWithItsOwnHistoryNeverClaims(t *testing.T) {
	opts := testOptions(t)
	installFakeAgent(t, opts)
	b, stop := testBackend(t, opts)
	defer stop()
	call(t, b, http.MethodPost, "/sessions/"+foreignID+"/claim", claimBody(t, opts.Dir, "hello"), 501, nil)
	if managed, err := ManagedSession(opts.StateDir, opts.Root, foreignID); err != nil || managed {
		t.Fatalf("managed = %v, %v", managed, err)
	}
}

// Some agents create a session they are asked to load but do not have.
func TestASessionTheAgentNoLongerListsIsNotLoaded(t *testing.T) {
	opts := replayOptions(t)
	opts.Agent.Replay.ListedOnly = true
	cliTurn(t, opts, "one")
	b, stop := testBackend(t, opts)
	t.Cleanup(stop)
	unlisted, loads := filepath.Join(opts.Dir, "unlisted"), filepath.Join(opts.Dir, "load-servers")
	if err := os.WriteFile(unlisted, nil, 0600); err != nil {
		t.Fatal(err)
	}
	call(t, b, http.MethodPost, replayPath+"/claim", claimBody(t, opts.Dir, "two"), 422, nil)
	checkUnclaimed(t, b, opts)
	if _, err := os.Stat(loads); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("loaded a deleted session: %v", err)
	}
	if err := os.Remove(unlisted); err != nil {
		t.Fatal(err)
	}
	call(t, b, http.MethodPost, replayPath+"/claim", claimBody(t, opts.Dir, "two"), 204, nil)
	waitStatus(t, b, db.StatusDone)
}

func TestValidIDAllowsAnAgentsPrefix(t *testing.T) {
	for id, want := range map[string]bool{
		fakeID: true, "sess_" + fakeID: true, "": false, "sess_": false, "_" + fakeID: false, "sess_x_" + fakeID: false,
		"../_" + fakeID: false, "SESS_" + fakeID: false, "sess_" + strings.ToUpper(fakeID): false, strings.Repeat("a", 17) + "_" + fakeID: false,
	} {
		if got := ValidID(id); got != want {
			t.Errorf("ValidID(%q) = %v, want %v", id, got, want)
		}
	}
}
