package acpbackend

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/google/uuid"
	"github.com/ocman/ocman/internal/db"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
)

// readSession runs an agent that records a session from its first prompt only,
// and whose record Ocman reads itself.
func readSession(t *testing.T, change func(*Replay, Options)) (*backend, Options, *session) {
	t.Helper()
	opts := replayOptions(t)
	r := *opts.Agent.Replay
	r.Unsaved = true
	r.Read = func(ctx context.Context, root, id string) (Stored, error) {
		if root != opts.Root || id != fakeID {
			t.Errorf("read %s in %s", id, root)
		}
		data, err := os.ReadFile(filepath.Join(opts.Dir, "stored.jsonl"))
		if err != nil {
			return Stored{}, err
		}
		conv := acpexec.NewReplayConverter(id, 1)
		for line := range strings.Lines(string(data)) {
			var u acp.SessionUpdate
			if err := json.Unmarshal([]byte(line), &u); err != nil {
				return Stored{}, err
			}
			conv.Apply(u)
		}
		return Stored{ReplayConverter: conv}, nil
	}
	if change != nil {
		change(&r, opts)
	}
	opts.Agent.Replay = &r
	b, stop := testBackend(t, opts)
	t.Cleanup(stop)
	call(t, b, http.MethodPost, "/sessions", `{}`, 200, nil)
	return b, opts, b.get(fakeID)
}

func loads(t *testing.T, opts Options) int {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(opts.Dir, "load-servers"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return strings.Count(string(data), "\n")
}

func TestAnUnsavedSessionStaysOpenUntilItsFirstPrompt(t *testing.T) {
	b, opts, s := readSession(t, nil)
	if !locked(opts) {
		t.Fatal("the new session was closed, which loses it")
	}
	b.mu.Lock()
	s.freshUntil = time.Time{}
	b.mu.Unlock()
	b.reapClients(time.Now().Add(clientIdleTimeout + time.Second))
	if residentClient(b, s) == nil {
		t.Fatal("the reaper stopped an unsaved session")
	}
	// A refused model must not lose the session either.
	call(t, b, http.MethodPost, replayPath+"/send", `{"Message":"hello","Model":"replayer/bad-model"}`, 500, nil)
	waitStatus(t, b, db.StatusError)
	sendReplay(t, b, `{"Message":"hello"}`, db.StatusDone)
	if n := loads(t, opts); n != 0 || locked(opts) {
		t.Fatalf("first turn: %d loads, locked = %v", n, locked(opts))
	}
	if ids, _ := shownParts(t, b); !slices.Equal(ids, storedPartIDs(storedReplay(t, opts))) || len(ids) == 0 {
		t.Fatalf("shown %q", ids)
	}
	// From then on a turn loads the session once, and reads the rest itself.
	sendReplay(t, b, `{"Message":"again"}`, db.StatusDone)
	if n := loads(t, opts); n != 1 || locked(opts) {
		t.Fatalf("second turn: %d loads, locked = %v", n, locked(opts))
	}
	if ids, _ := shownParts(t, b); !slices.Equal(ids, storedPartIDs(storedReplay(t, opts))) {
		t.Fatalf("shown %q", ids)
	}
	b.reapClients(time.Now().Add(clientIdleTimeout + time.Second))
	if residentClient(b, s) != nil {
		t.Fatal("a saved session kept its child")
	}
}

func TestUnsavedSessionsAreCappedAfterOtherChildren(t *testing.T) {
	b, _, _ := readSession(t, nil)
	now := time.Now()
	b.mu.Lock()
	delete(b.sessions, fakeID)
	b.mu.Unlock()
	var sessions []*session
	for i := range maxResidentClients + 2 {
		s := &session{id: uuid.NewString(), dir: b.opts.Dir, status: db.StatusDone, created: now.UnixMilli()}
		c, err := b.launch(t.Context(), s)
		if err != nil {
			t.Fatal(err)
		}
		// The most recently used one is saved, so it can be resumed.
		s.client, s.used, s.replay.unsaved = c, now.Add(time.Duration(i)*time.Second), i != maxResidentClients+1
		b.mu.Lock()
		b.sessions[s.id] = s
		b.mu.Unlock()
		sessions = append(sessions, s)
	}
	b.reapClients(now.Add(time.Minute))
	for i, s := range sessions {
		if stopped, want := residentClient(b, s) == nil, i == 0 || i == maxResidentClients+1; stopped != want {
			t.Errorf("session %d stopped = %v", i, stopped)
		}
	}
}

func TestASessionOpenedElsewhereDuringTheLoadIsRefused(t *testing.T) {
	elsewhere, open := errors.New("elsewhere"), false
	b, opts, s := readSession(t, func(r *Replay, opts Options) {
		r.Busy = func(err error) bool { return errors.Is(err, elsewhere) }
		r.Recheck = func(root, id string, pid int) error {
			if root != opts.Root || id != fakeID || pid <= 0 || !locked(opts) {
				t.Errorf("rechecked %s in %s for process %d", id, root, pid)
			}
			if open {
				return elsewhere
			}
			return nil
		}
	})
	sendReplay(t, b, `{"Message":"hello"}`, db.StatusDone)
	before := len(storedPartIDs(storedReplay(t, opts)))
	open = true
	call(t, b, http.MethodPost, replayPath+"/send", `{"Message":"again"}`, http.StatusConflict, nil)
	if locked(opts) || len(storedPartIDs(storedReplay(t, opts))) != before {
		t.Fatal("the refused turn was sent or holds the session")
	}
	open = false
	sendReplay(t, b, `{"Message":"again"}`, db.StatusDone)
	if residentClient(b, s) == nil {
		t.Fatal("the turn has no child")
	}
}

func TestAnUnsavedSessionIsStoppedEventually(t *testing.T) {
	b, _, s := readSession(t, nil)
	b.mu.Lock()
	s.freshUntil, s.created = time.Time{}, time.Now().Add(-unsavedKeep).UnixMilli()
	b.mu.Unlock()
	b.reapClients(time.Now().Add(clientIdleTimeout + time.Second))
	if residentClient(b, s) != nil {
		t.Fatal("an abandoned session kept its child")
	}
}

func TestAPromptWithoutARecordKeepsAnUnsavedSession(t *testing.T) {
	b, opts, _ := readSession(t, nil)
	sendReplay(t, b, `{"Message":"forget"}`, db.StatusDone)
	if ids, _ := shownParts(t, b); len(ids) != 0 || !locked(opts) {
		t.Fatalf("shown %q, locked = %v", ids, locked(opts))
	}
	sendReplay(t, b, `{"Message":"hello"}`, db.StatusDone)
	if ids, _ := shownParts(t, b); loads(t, opts) != 0 || !slices.Equal(ids, storedPartIDs(storedReplay(t, opts))) {
		t.Fatalf("shown %q after %d loads", ids, loads(t, opts))
	}
}

func TestAFailureInTheRecordFailsTheTurn(t *testing.T) {
	b, _, _ := readSession(t, func(r *Replay, _ Options) {
		read := r.Read
		r.Read = func(ctx context.Context, root, id string) (Stored, error) {
			stored, err := read(ctx, root, id)
			stored.Failure = "quota reached"
			return stored, err
		}
	})
	sendReplay(t, b, `{"Message":"hello"}`, db.StatusError)
	found := failures(replayedEvents(t, b))
	if len(found) != 1 || !strings.Contains(found[0].Message, "quota reached") {
		t.Fatalf("failures = %+v", found)
	}
}

func TestAnUnreadableRecordRefusesTheTurn(t *testing.T) {
	broken := false
	b, opts, _ := readSession(t, func(r *Replay, _ Options) {
		read := r.Read
		r.Read = func(ctx context.Context, root, id string) (Stored, error) {
			if broken {
				return Stored{}, errors.New("broken")
			}
			return read(ctx, root, id)
		}
	})
	sendReplay(t, b, `{"Message":"hello"}`, db.StatusDone)
	broken = true
	call(t, b, http.MethodPost, replayPath+"/send", `{"Message":"again"}`, http.StatusUnprocessableEntity, nil)
	if locked(opts) {
		t.Fatal("the refused turn holds the session")
	}
}

func TestLiveUpdatesCanBeChangedOrLeftOut(t *testing.T) {
	b, _, _ := readSession(t, func(r *Replay, _ Options) {
		r.Update = func(p acp.SessionNotification) (acp.SessionUpdate, bool) {
			u := p.Update
			if chunk := u.AgentMessageChunk; chunk != nil {
				c := *chunk
				c.Content = acp.TextBlock("changed")
				u.AgentMessageChunk = &c
			}
			return u, u.AgentThoughtChunk == nil
		}
	})
	sendReplay(t, b, `{"Message":"hello"}`, db.StatusDone)
	live := ""
	for _, e := range replayedEvents(t, b) {
		if strings.HasPrefix(e.Type, "message.part.") {
			live += string(e.Properties)
		}
	}
	if before, _, _ := strings.Cut(live, `"reasoning"`); !strings.Contains(before, "changed") {
		t.Fatalf("parts = %s", live)
	}
}
