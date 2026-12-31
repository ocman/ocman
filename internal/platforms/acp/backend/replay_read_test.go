package acpbackend

import (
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
	r.Read = func(root, id string) (Stored, error) {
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
	if b.stopIdle(s) || residentClient(b, s) == nil {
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
		r.Read = func(root, id string) (Stored, error) {
			stored, err := read(root, id)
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
		r.Read = func(root, id string) (Stored, error) {
			if broken {
				return Stored{}, errors.New("broken")
			}
			return read(root, id)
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
