package acpbackend

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/convevents"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/sessionfailure"
)

// failureSession starts a session whose agent explains refused prompts.
func failureSession(t *testing.T, failure func(error) string) (*backend, Options, *session) {
	t.Helper()
	opts := replayOptions(t)
	opts.Agent.Failure = failure
	b, stop := testBackend(t, opts)
	t.Cleanup(stop)
	var created platforms.CreateSessionResponse
	call(t, b, http.MethodPost, "/sessions", `{}`, 200, &created)
	return b, opts, b.get(created.ID)
}

func refusal(err error) string {
	var rpc *acp.RequestError
	var data struct{ Message string }
	if !errors.As(err, &rpc) || rpc.Code != -32003 || json.Unmarshal(rpc.Data, &data) != nil {
		return ""
	}
	return data.Message
}

// replayedEvents reads every unacknowledged event, as a reconnecting ocman does.
func replayedEvents(t *testing.T, b *backend) []providerprotocol.Event {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	cancel() // the handler writes the recorded events before it waits
	w := httptest.NewRecorder()
	b.sup.ServeHTTP(w, httptest.NewRequestWithContext(ctx, http.MethodGet, "/events", nil))
	var events []providerprotocol.Event
	for line := range strings.Lines(w.Body.String()) {
		data, ok := strings.CutPrefix(line, "data:")
		var e providerprotocol.Event
		if !ok {
			continue
		}
		if err := json.Unmarshal([]byte(data), &e); err != nil {
			t.Fatal(err)
		}
		events = append(events, e)
	}
	if len(events) == 0 {
		t.Fatalf("no events: %s", w.Body)
	}
	return events
}

func failures(events []providerprotocol.Event) (found []sessionfailure.Failure) {
	for _, e := range events {
		if f, ok := sessionfailure.Parse(e.Properties); e.Type == "session.error" && ok {
			found = append(found, f)
		}
	}
	return found
}

func TestReplayFailureIsShownOnceBeforeTheTurnEnds(t *testing.T) {
	b, opts, s := failureSession(t, refusal)
	sendReplay(t, b, `{"Message":"limit"}`, db.StatusError)
	events := replayedEvents(t, b)
	found := failures(events)
	if len(found) != 1 || !strings.HasPrefix(found[0].Message, "Weekly usage limit reached.") || found[0].EventID == "" {
		t.Fatalf("failures = %+v", found)
	}
	var end []string
	for _, e := range events[len(events)-3:] {
		end = append(end, e.Type)
	}
	if want := []string{"session.error", "session.status", "session.idle"}; !slices.Equal(end, want) {
		t.Fatalf("the turn ended with %q", end)
	}
	// Live view and stored history build the notice, a message and its part, from
	// the recorded event, so reading the events again repeats the same two.
	message, part := convevents.TurnFailureEntries(found[0])
	message2, part2 := convevents.TurnFailureEntries(failures(replayedEvents(t, b))[0])
	if !reflect.DeepEqual(message, message2) || !reflect.DeepEqual(part, part2) || part.MessageID != message.ID {
		t.Fatalf("replay made another notice: %+v %+v, %+v %+v", message, part, message2, part2)
	}
	// Grok stored the prompt without an answer.
	stored := storedReplay(t, opts)
	if ids, _ := shownParts(t, b); !slices.Equal(ids, []string{fakeID + ":acp:0:text"}) || !slices.Equal(ids, storedPartIDs(stored)) {
		t.Fatalf("shown %q", ids)
	}
	confirmReplay(t, b, stored)
	if !b.canAck(s) || locked(opts) {
		t.Fatal("the failed turn is still held")
	}
	sendReplay(t, b, `{"Message":"hello"}`, db.StatusDone)
	if found := failures(replayedEvents(t, b)); len(found) != 1 {
		t.Fatalf("failures after a good turn = %+v", found)
	}
}

func TestReplayFailureKeepsAPromptTheAgentDidNotStore(t *testing.T) {
	b, opts, s := failureSession(t, refusal)
	sendReplay(t, b, `{"Message":"limit forgotten"}`, db.StatusError)
	events, shown := replayedEvents(t, b), false
	for _, e := range events {
		shown = shown || e.Type == "message.part.updated" && strings.Contains(string(e.Properties), "limit forgotten")
		if strings.HasSuffix(e.Type, ".removed") {
			t.Fatalf("the prompt was retracted: %s", e.Properties)
		}
	}
	if !shown || len(failures(events)) != 1 {
		t.Fatalf("shown = %v, failures = %+v", shown, failures(events))
	}
	// Nothing will confirm it, so it must not hold acknowledgment.
	if !b.canAck(s) {
		t.Fatal("an unstored prompt is retained")
	}
	sendReplay(t, b, `{"Message":"hello"}`, db.StatusDone)
	if ids, _ := shownParts(t, b); !slices.Equal(ids, storedPartIDs(storedReplay(t, opts))) {
		t.Fatalf("shown %q", ids)
	}
}

func TestReplayFailureWithoutAReasonIsNotShown(t *testing.T) {
	for name, failure := range map[string]func(error) string{"unset": nil, "empty": func(error) string { return "" }} {
		t.Run(name, func(t *testing.T) {
			b, _, _ := failureSession(t, failure)
			sendReplay(t, b, `{"Message":"limit"}`, db.StatusError)
			for _, e := range replayedEvents(t, b) {
				if e.Type == "session.error" {
					t.Fatalf("published %s", e.Properties)
				}
			}
		})
	}
}

// Content the supervisor refuses must not take the reason with it, nor repeat it.
func TestSettlementKeepsTheReasonWhenContentIsRefused(t *testing.T) {
	reason := event("session.error", map[string]any{"sessionID": fakeID, "error": map[string]string{"message": "limit"}})
	refused := event("message.updated", map[string]any{}) // names no session
	for name, content := range map[string][]providerprotocol.Event{"before": {refused, reason}, "after": {reason, refused}} {
		t.Run(name, func(t *testing.T) {
			b, _, s := replaySession(t)
			tr := beginTestTurn(t, b, s, "replay-live")
			b.publishSettlement(s, tr, content, db.StatusError, func(status db.SessionStatus) {
				b.mu.Lock()
				s.status, s.turn = status, nil
				b.mu.Unlock()
			})
			if found := failures(replayedEvents(t, b)); len(found) != 1 || b.sup.Active(fakeID) {
				t.Fatalf("failures = %+v, active = %v", found, b.sup.Active(fakeID))
			}
		})
	}
}

func TestReplayNeverCreatesTheAgentsDirectory(t *testing.T) {
	opts := replayOptions(t)
	opts.Root = filepath.Join(opts.Dir, "missing")
	_, _, err := open(t.Context(), opts)
	if err == nil || !strings.Contains(err.Error(), "Replayer data directory "+opts.Root+" does not exist") {
		t.Fatalf("open = %v", err)
	}
	for _, path := range []string{opts.Root, opts.StateDir} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s was created: %v", path, err)
		}
	}
	if err := os.WriteFile(opts.Root, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := open(t.Context(), opts); err == nil || !strings.Contains(err.Error(), "is not a directory") {
		t.Fatalf("open on a file = %v", err)
	}
	opts.Root = filepath.Join(opts.Root, "below")
	if _, _, err := open(t.Context(), opts); err == nil || !strings.Contains(err.Error(), "reading Replayer data directory") {
		t.Fatalf("open below a file = %v", err)
	}
}
