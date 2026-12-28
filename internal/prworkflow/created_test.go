package prworkflow

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/platforms"
)

var createdAt = time.UnixMilli(1_800_000_000_000)

func shellPart(command, output string) db.Part {
	return toolPart("bash", command, output)
}

func toolPart(tool, command, output string) db.Part {
	data, _ := json.Marshal(map[string]any{"type": "tool", "tool": tool, "state": map[string]any{
		"status": "completed", "input": map[string]any{"command": command}, "output": output,
		"time": map[string]any{"start": createdAt.UnixMilli(), "end": createdAt.Add(3 * time.Second).UnixMilli()},
	}})
	return db.Part{TimeCreated: createdAt.UnixMilli(), Data: data}
}

func textPart(text string) db.Part {
	data, _ := json.Marshal(map[string]any{"type": "text", "text": text})
	return db.Part{TimeCreated: createdAt.UnixMilli(), Data: data}
}

func TestCreatedPRsFindsCreateCommands(t *testing.T) {
	const github, forgejo = "https://github.com/team/repo/pull/42", "https://forge.example.com:3000/team/repo/pulls/42"
	hub, tea := prRef{"github.com", "team/repo", 42}, prRef{"forge.example.com:3000", "team/repo", 42}
	for _, tc := range []struct {
		name  string
		parts Transcript
		want  []prRef
	}{
		{"gh", Transcript{shellPart("git push && gh pr create --fill", github)}, []prRef{hub}},
		{"gh with flags first", Transcript{shellPart("gh -R team/repo pr new --fill", github)}, []prRef{hub}},
		{"tea after a push", Transcript{shellPart("git push -u origin HEAD &&\ntea pulls create --base main --description-file - <<'EOF'\n## Summary\nEOF", "created\n"+forgejo)}, []prRef{tea}},
		{"tea short form", Transcript{shellPart("tea pr c -t x", forgejo)}, []prRef{tea}},
		{"API", Transcript{shellPart("gh api repos/team/repo/pulls -f title=x", `{"url":"https://api.github.com/repos/team/repo/pulls/42","html_url":"`+github+`"}`)}, []prRef{hub}},
		{"MCP", Transcript{toolPart("github_create_pull_request", "", github)}, []prRef{hub}},
		{"output cut off", Transcript{shellPart("gh pr create --fill | head -0", ""), textPart("no link"), textPart("Opened " + github)}, []prRef{hub}},
		{"mentioned before", Transcript{textPart(github), shellPart("gh pr create --fill | head -0", "")}, nil},
		{"only viewed", Transcript{shellPart("gh pr view 42", github), shellPart("tea pulls list", forgejo), shellPart("gh api repos/team/repo/pulls", github)}, nil},
		{"commented through the API", Transcript{shellPart("gh api repos/team/repo/pulls/42/comments/1/replies -f body=Fixed", github)}, nil},
		{"unreadable", Transcript{{Data: json.RawMessage(`{`)}, textPart(github)}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []prRef
			for _, c := range createdPRs(tc.parts) {
				got = append(got, c.prRef)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

// createdFixture is a fixture whose local session s1 reported these transcripts.
func createdFixture(t *testing.T, transcripts ...Transcript) *fixture {
	x := newFixture(t)
	x.f.pr.CreatedAt = createdAt.Add(time.Second)
	x.m.createdRetry = []time.Duration{0, 0}
	x.m.turnEnds.Store("s1", time.Now().Add(-time.Hour)) // an earlier turn was seen
	x.m.d.Output = func(_ context.Context, platform, id string) (Output, error) {
		return Output{Target{Platform: platform, SessionID: id, Directory: "/repo", RemoteID: "local"}, transcripts, time.Now()}, nil
	}
	return x
}

// idle ends a turn and waits for the scan it starts.
func (x *fixture) idle(t *testing.T) {
	t.Helper()
	var bus module.Bus
	x.m.created = module.Workers{}
	x.m.Subscribe(&bus)
	bus.PublishSessionIdle(t.Context(), module.SessionIdle{Platform: "codex", Route: "cnx_work", SessionID: "s1"})
	x.m.created.Close()
}

func (x *fixture) count(t *testing.T, id string) int {
	t.Helper()
	links, err := x.m.links(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return len(links)
}

var ghCreate = shellPart("gh pr create --fill", "https://github.com/team/repo/pull/42")

func TestEndedTurnLinksCreatedPR(t *testing.T) {
	x := createdFixture(t, Transcript{ghCreate})
	x.idle(t)
	l := x.only(t)
	if l.Platform != "cnx_work" || l.Directory != "/repo" || l.RemoteID != "local" || l.Remote.Host != "github.com" ||
		l.Remote.Type != forge.RemoteTypeGitHub || l.Remote.Repo != "team/repo" || l.Number != 42 || l.PR.Title != "Improve setup" || l.Watching {
		t.Fatalf("link = %+v", l)
	}
	reads := x.f.reads
	x.idle(t)
	if x.count(t, "s1") != 1 || x.f.reads != reads {
		t.Fatalf("a linked PR was read again: %d reads, then %d", reads, x.f.reads)
	}
}

func TestSubagentPRLinksToItsParent(t *testing.T) {
	x := createdFixture(t, Transcript{textPart("done")}, Transcript{ghCreate})
	x.idle(t)
	x.only(t)
}

// Agents link PRs themselves too, and may already watch them.
func TestEndedTurnKeepsAnExistingLink(t *testing.T) {
	x := createdFixture(t, Transcript{shellPart("gh pr create", "https://github.com/Team/Repo/pull/42")})
	x.link(t)
	x.watch(t)
	x.idle(t)
	if !x.only(t).Watching {
		t.Fatal("the watch was reset")
	}
}

func TestEndedTurnIgnoresPRsCreatedAtAnotherTime(t *testing.T) {
	for name, at := range map[string]time.Time{"unknown": {}, "before": createdAt.Add(-time.Hour), "after": createdAt.Add(time.Hour)} {
		t.Run(name, func(t *testing.T) {
			x := createdFixture(t, Transcript{ghCreate})
			x.f.pr.CreatedAt = at
			x.idle(t)
			x.idle(t)
			if x.count(t, "s1") != 0 || x.f.reads != 1 {
				t.Fatalf("links=%d reads=%d", x.count(t, "s1"), x.f.reads)
			}
		})
	}
}

func TestUnlinkedPRIsNotLinkedAgain(t *testing.T) {
	x := createdFixture(t, Transcript{ghCreate})
	x.idle(t)
	x.request(t, "pull-requests", `{"action":"unlink","host":"github.com","repo":"team/repo","number":42}`, 204)
	x.idle(t)
	if x.count(t, "s1") != 0 {
		t.Fatal("the unlinked PR came back")
	}
	x.link(t) // a person still can
	x.only(t)
}

func TestFailedCreatedLinkRetriesOnNextTurn(t *testing.T) {
	x := createdFixture(t, Transcript{ghCreate})
	output := x.m.d.Output
	for name, fail := range map[string]func() func(){
		"forge": func() func() {
			x.f.err = errors.New("unavailable")
			return func() { x.f.err = nil }
		},
		"transcript": func() func() {
			x.m.d.Output = func(context.Context, string, string) (Output, error) { return Output{}, errors.New("not stored") }
			return func() { x.m.d.Output = output }
		},
		"unknown forge": func() func() {
			resolve := x.m.d.ResolveForge
			x.m.d.ResolveForge = func(forge.Remote) (forge.Forge, bool) { return nil, false }
			return func() { x.m.d.ResolveForge = resolve }
		},
		"conversation": func() func() {
			x.m.d.Conversation = func(context.Context, string, string) (string, string, error) { return "", "", errors.New("busy") }
			return func() { x.m.d.Conversation = nil }
		},
		"switching": func() func() {
			x.m.d.AdmitChange = func(context.Context, string) (func(), error) { return nil, errors.New("switching") }
			return func() { x.m.d.AdmitChange = nil }
		},
	} {
		restore := fail()
		x.idle(t)
		if x.count(t, "s1") != 0 {
			t.Fatalf("%s: linked despite the failure", name)
		}
		restore()
	}
	x.idle(t)
	x.only(t)
}

func TestCreatedPRBelongsToTheSwitchedConversation(t *testing.T) {
	x := createdFixture(t, Transcript{ghCreate})
	released := false
	x.m.d.AdmitChange = func(context.Context, string) (func(), error) { return func() { released = true }, nil }
	x.m.d.Conversation = func(_ context.Context, platform, _ string) (string, string, error) { return platform, "root", nil }
	x.idle(t)
	if x.count(t, "root") != 1 || x.count(t, "s1") != 0 || !released {
		t.Fatalf("root=%d s1=%d released=%v", x.count(t, "root"), x.count(t, "s1"), released)
	}
}

func TestCreatedPRBelongsToTheHubConversationRoutedHere(t *testing.T) {
	x := createdFixture(t, Transcript{ghCreate})
	if err := x.m.setRoute(t.Context(), "hub", "cnx_work", "s1"); err != nil {
		t.Fatal(err)
	}
	x.idle(t)
	if x.count(t, "hub") != 1 || x.count(t, "s1") != 0 {
		t.Fatalf("hub=%d s1=%d", x.count(t, "hub"), x.count(t, "s1"))
	}
}

// A turn's end can be announced before its last output is in history.
func TestEndedTurnIsReadAgainUntilStored(t *testing.T) {
	for name, tc := range map[string]struct {
		storedOn, wantReads, wantLinks int
	}{"stored at once": {1, 1, 1}, "stored late": {3, 3, 1}, "never stored": {9, 3, 0}} {
		t.Run(name, func(t *testing.T) {
			x := createdFixture(t, Transcript{ghCreate})
			stored, reads := x.m.d.Output, 0
			x.m.d.Output = func(ctx context.Context, platform, id string) (Output, error) {
				reads++
				out, err := stored(ctx, platform, id)
				if reads < tc.storedOn {
					out.Transcripts, out.CompletedAt = nil, time.Now().Add(-time.Hour) // the previous turn
				}
				return out, err
			}
			x.idle(t)
			if reads != tc.wantReads || x.count(t, "s1") != tc.wantLinks {
				t.Fatalf("reads=%d links=%d", reads, x.count(t, "s1"))
			}
		})
	}
}

// The previous turn can have ended moments ago, so its time alone does not show
// that the turn that just ended is stored.
func TestCloselySpacedTurnIsNotMistakenForThePreviousOne(t *testing.T) {
	x := createdFixture(t, Transcript{ghCreate})
	now := time.Now()
	x.m.d.Now = func() time.Time { return now }
	stored, reads := x.m.d.Output, 0
	first := now.Add(-time.Millisecond)
	x.m.d.Output = func(ctx context.Context, platform, id string) (Output, error) {
		reads++
		out, err := stored(ctx, platform, id)
		out.CompletedAt = first
		if reads <= 2 { // the first turn, then the second before it is stored
			out.Transcripts = nil
		} else {
			out.CompletedAt = now.Add(-time.Millisecond)
		}
		return out, err
	}
	x.idle(t)
	if reads != 1 {
		t.Fatalf("the first turn took %d reads", reads)
	}
	now = now.Add(time.Second)
	x.idle(t)
	if reads != 3 || x.count(t, "s1") != 1 {
		t.Fatalf("reads=%d links=%d", reads, x.count(t, "s1"))
	}
}

// After a restart no earlier event tells whether a recent turn in history is
// the one that just ended.
func TestFirstObservedTurnIsNotMistakenForAnEarlierOne(t *testing.T) {
	x := createdFixture(t, Transcript{ghCreate})
	x.m.turnEnds.Clear()
	now := time.Now()
	x.m.d.Now = func() time.Time { return now }
	stored, reads := x.m.d.Output, 0
	x.m.d.Output = func(ctx context.Context, platform, id string) (Output, error) {
		reads++
		out, err := stored(ctx, platform, id)
		out.CompletedAt = now.Add(-time.Millisecond)
		if reads == 1 {
			out.Transcripts, out.CompletedAt = nil, now.Add(-time.Second)
		}
		return out, err
	}
	x.idle(t)
	if x.count(t, "s1") != 1 {
		t.Fatalf("not linked after %d reads", reads)
	}
}

func TestShutdownStopsWaitingForTheStoredTurn(t *testing.T) {
	x := createdFixture(t)
	x.m.createdRetry = []time.Duration{time.Hour}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	x.m.linkTurnPRs(ctx, "cnx_work", "s1", time.Now().Add(time.Hour))
}

func TestOneTurnReadsAFewPRs(t *testing.T) {
	var parts Transcript
	for range maxCreatedPRs + 5 {
		parts = append(parts, ghCreate)
	}
	x := createdFixture(t, parts)
	x.f.err = errors.New("unavailable")
	x.idle(t)
	if x.f.reads != maxCreatedPRs {
		t.Fatalf("reads = %d", x.f.reads)
	}
}

func TestSubscribeWithoutTranscripts(t *testing.T) {
	x := newFixture(t)
	x.idle(t)
	if x.f.reads != 0 {
		t.Fatal("read the forge without a transcript")
	}
}

var _ module.Subscriber = (*Module)(nil)

func callerRequest(kind, id string, args map[string]any) (m *Module, call func() (string, string, error)) {
	m = New(Deps{
		FindSessions: func(context.Context, string, string, string) ([]Target, error) {
			return []Target{{SessionID: "other", Platform: "cnx_other", Directory: "/repo", RemoteID: "local"}, {SessionID: "s1", Platform: "cnx_work", Directory: "/repo", RemoteID: "local"}}, nil
		},
		Caller: func(_ context.Context, kind, native string) (Target, error) {
			if kind != "codex" || native != "native" {
				return Target{}, platforms.ErrNotFound
			}
			return Target{SessionID: "s1", Platform: "cnx_work", Directory: "/repo", RemoteID: "local"}, nil
		},
	})
	return m, func() (string, string, error) {
		req := toolRequest(args)
		req.Header = map[string][]string{"X-Ocman-Caller-Platform": {kind}, "X-Ocman-Caller-Session": {id}}
		req, err := m.lookupToolSession(context.Background(), req)
		return req.GetString("session_id", ""), req.GetString("platform", ""), err
	}
}

// Many sessions can share a checkout, so the directory alone is ambiguous.
func TestPRToolUsesTheCallingSession(t *testing.T) {
	for name, args := range map[string]map[string]any{
		"nothing":   {"action": "link"},
		"directory": {"action": "link", "directory": "/repo"},
		"kind":      {"action": "link", "directory": "/repo", "platform": "codex", "remote_id": "local"},
		"session":   {"action": "link", "session_id": "s1"},
	} {
		t.Run(name, func(t *testing.T) {
			_, call := callerRequest("codex", "native", args)
			if id, platform, err := call(); err != nil || id != "s1" || platform != "cnx_work" {
				t.Fatalf("got %q on %q, %v", id, platform, err)
			}
		})
	}
}

func TestPRToolCallerDoesNotReplaceAnotherTarget(t *testing.T) {
	for name, tc := range map[string]struct {
		id   string
		args map[string]any
		want string
	}{
		"other session":   {"native", map[string]any{"action": "link", "directory": "/repo", "session_id": "other"}, "other"},
		"other platform":  {"native", map[string]any{"action": "link", "directory": "/repo", "platform": "cnx_other"}, "other"},
		"other owner":     {"native", map[string]any{"action": "link", "remote_id": "box"}, ""},
		"other directory": {"native", map[string]any{"action": "link", "directory": "/elsewhere"}, ""},
		"unknown caller":  {"forged", map[string]any{"action": "link", "directory": "/repo"}, ""},
		"malformed":       {"native", map[string]any{"action": "link", "platform": 42}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			_, call := callerRequest("codex", tc.id, tc.args)
			if id, _, _ := call(); id != tc.want {
				t.Fatalf("got %q, want %q", id, tc.want)
			}
		})
	}
}
