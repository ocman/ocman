package server

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/asides"
	"github.com/ocman/ocman/internal/convevents"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/module/moduletest"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessionhandoff"
	"github.com/ocman/ocman/internal/state"
)

const (
	asideRoot    = "ocm_00000000-0000-4000-8000-0000000000a1"
	asideBinding = "ocm_00000000-0000-4000-8000-0000000000a2"
)

// asideHelperFake answers side questions; every mutation of its sessions fails
// the test, because an aside must never reach the main thread.
type asideHelperFake struct {
	*fakePlatform
	asked chan platforms.ToolFreeHelperRequest
}

func (f asideHelperFake) RunToolFreeHelper(_ context.Context, req platforms.ToolFreeHelperRequest) (*platforms.ToolFreeHelperResult, error) {
	f.asked <- req
	return &platforms.ToolFreeHelperResult{Text: "side answer"}, nil
}
func (asideHelperFake) CleanToolFreeHelper(context.Context, string) error { return nil }

func newAsideFake(t *testing.T, platform, id string, messages []db.Message, parts []db.Part) asideHelperFake {
	session := db.Session{ID: id, Platform: platform, Directory: "/repo", Status: "busy"}
	return asideHelperFake{asked: make(chan platforms.ToolFreeHelperRequest, 10), fakePlatform: &fakePlatform{PlatformID: platform,
		SessionList: []db.Session{session},
		Caps:        platforms.Capabilities{Composer: true, Asides: true},
		SessionFn: func(string) (*platforms.SessionDetail, error) {
			return &platforms.SessionDetail{Session: &session, Messages: append([]db.Message(nil), messages...), Parts: append([]db.Part(nil), parts...),
				TotalMessages: len(messages), DefaultModel: "p/m"}, nil
		},
		SendMessageFn: func(platforms.SendMessageRequest) error { t.Error("aside sent a message"); return nil },
		AbortFn:       func(platforms.AbortRequest) error { t.Error("aside aborted the turn"); return nil },
		CreateSessionFn: func(platforms.CreateSessionRequest) (*platforms.CreateSessionResponse, error) {
			t.Error("aside created a session")
			return nil, nil
		},
	}}
}

func message(id, role, text string) (db.Message, db.Part) {
	data, _ := json.Marshal(map[string]string{"type": "text", "text": text})
	return db.Message{ID: id, TimeCreated: 1, Data: json.RawMessage(`{"role":"` + role + `"}`)}, db.Part{ID: "p-" + id, MessageID: id, Data: data}
}

func askAside(t *testing.T, h http.Handler, path, body string, want int) asides.Result {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != want {
		t.Fatalf("POST %s = %d %s", path, rec.Code, rec.Body)
	}
	var out asides.Result
	if want == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

// A side question asked mid-turn sees live output, and leaves the main
// session, its queue and every other listener alone.
func TestAsideDuringABusyTurnLeavesTheMainThreadAlone(t *testing.T) {
	srv, reg := newSessionsTestServer(t)
	live := make(chan string, 8)
	m, p := message("prompt", "user", "deploy it")
	fake := newAsideFake(t, "fake", "s1", []db.Message{m}, []db.Part{p})
	fake.ProxyEventsFn = func(ctx context.Context, _ string, w io.Writer, _ func()) error {
		_, _ = io.WriteString(w, "data: {\"type\":\"server.connected\",\"properties\":{}}\n\n")
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case f := <-live:
				_, _ = io.WriteString(w, f)
			}
		}
	}
	reg.Register(fake)
	t.Cleanup(srv.convStreamModule().Close)
	mux, err := srv.routes()
	if err != nil {
		t.Fatal(err)
	}
	hs := httptest.NewServer(mux)
	t.Cleanup(func() { hs.CloseClientConnections(); hs.Close() })
	stream, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, hs.URL+"/api/session/s1/stream?platform=fake", nil)
	resp, err := http.DefaultClient.Do(stream)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	r := bufio.NewReader(resp.Body)
	readOCE(t, r)
	live <- `data: {"type":"message.updated","properties":{"info":{"id":"reply","sessionID":"s1","role":"assistant","time":{"created":2}}}}` + "\n\n"
	live <- `data: {"type":"message.part.updated","properties":{"part":{"id":"p1","messageID":"reply","sessionID":"s1","type":"tool","tool":"bash","state":{"status":"running","input":{"command":"make deploy"},"output":"step 3 of 9"}}}}` + "\n\n"
	for env := readOCE(t, r); env.Event.EventType() != convevents.TypePartUpserted; env = readOCE(t, r) {
	}
	if err := srv.stateDB.EnqueueMessage(t.Context(), state.QueuedMessage{ID: "q", Platform: "fake", SessionID: "s1", Text: "next"}); err != nil {
		t.Fatal(err)
	}
	before, _ := json.Marshal(sidebarState(t, srv))
	events, stop := srv.broadcastHub.subscribe()
	defer stop()

	got := askAside(t, mux, "/api/session/s1/asides?platform=fake", `{"question":"which step?"}`, http.StatusOK)
	if got.Number != 1 {
		t.Fatalf("asked = %+v", got)
	}
	req := <-fake.asked
	if !strings.Contains(req.Prompt, "deploy it") || !strings.Contains(req.Prompt, "make deploy") || !strings.Contains(req.Prompt, "step 3 of 9") || req.Model != "p/m" || req.Directory != "/repo" {
		t.Fatalf("prompt = %s", req.Prompt)
	}
	waitFor(t, func() bool {
		res, err := srv.asidesModule().Do(t.Context(), "fake", asides.Request{Operation: asides.List, Root: "s1"})
		return err == nil && res.Asides[0].Exchanges[0].Status == asides.Answered
	})
	if after, _ := json.Marshal(sidebarState(t, srv)); string(after) != string(before) {
		t.Fatalf("main thread changed:\n%s\n%s", before, after)
	}
	for len(events.ch) > 0 {
		if ev := <-events.ch; ev.event != asides.Event {
			t.Fatalf("aside published %s %s", ev.event, ev.data)
		}
	}
}

func sidebarState(t *testing.T, srv *Server) map[string]any {
	t.Helper()
	queued, err := srv.stateDB.ListQueuedMessages(t.Context(), "fake", "s1")
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	srv.handleSessions(rec, httptest.NewRequest(http.MethodGet, "/api/sessions", nil))
	return map[string]any{"queue": queued, "sessions": rec.Body.String()}
}

// Asides belong to the conversation: after a switch the same list is served,
// and a new question sees both platforms' history.
func TestAsidesSurviveAPlatformSwitch(t *testing.T) {
	srv, reg := newSessionsTestServer(t)
	m1, p1 := message("one", "user", "original task")
	m2, p2 := message("two", "user", "continue here")
	old, next := newAsideFake(t, "old", asideRoot, []db.Message{m1}, []db.Part{p1}), newAsideFake(t, "test", asideBinding, []db.Message{m2}, []db.Part{p2})
	reg.Register(old)
	reg.Register(next)
	// Stand in for withOwnedSessionPath, which names the current binding.
	routes := moduletest.Mount(srv.asidesModule())
	mux := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a, err := srv.handoffModule().Active(r.Context(), asideRoot); err == nil && a.Root != "" {
			r = r.WithContext(sessionhandoff.WithSegment(r.Context(), a))
			r.URL.Path = strings.Replace(r.URL.Path, asideRoot, a.Binding, 1)
		}
		routes.ServeHTTP(w, r)
	})
	askAside(t, mux, "/api/session/"+asideRoot+"/asides?platform=old", `{"question":"first?"}`, http.StatusOK)
	if req := <-old.asked; req.SessionID != asideRoot {
		t.Fatalf("asked on %s", req.SessionID)
	}
	waitFor(t, func() bool {
		res, _ := srv.asidesModule().Do(t.Context(), "old", asides.Request{Operation: asides.List, Root: asideRoot})
		return res.Asides[0].Exchanges[0].Status == asides.Answered
	})
	if _, err := srv.stateDB.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count) VALUES(?,0,?,'old',0,1),(?,1,?,'test',0,NULL)`, asideRoot, asideRoot, asideRoot, asideBinding); err != nil {
		t.Fatal(err)
	}
	got := askAside(t, mux, "/api/session/"+asideRoot+"/asides?platform=test", `{"question":"second?"}`, http.StatusOK)
	if got.Number != 2 || len(got.Asides) != 2 {
		t.Fatalf("after switch = %+v", got)
	}
	req := <-next.asked
	if req.SessionID != asideBinding || !strings.Contains(req.Prompt, "original task") || !strings.Contains(req.Prompt, "continue here") || !strings.Contains(req.Prompt, `["btw-1","first?","side answer"]`) {
		t.Fatalf("prompt = %+v", req)
	}
}

// A send, switch or other mutation holds the conversation lock; a side
// question neither waits for it nor makes it fail.
func TestAsideWritesDoNotTakeTheConversationLock(t *testing.T) {
	srv, id := canonicalHTTPFixture(t)
	release, ok := srv.handoffModule().Lock(id)
	if !ok {
		t.Fatal("conversation is locked")
	}
	defer release()
	handler := srv.withOwnedSessionPath(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	for path, want := range map[string]int{"/asides": 204, "/asides/1/reply": 204, "/message": 409, "/asides-other": 409} {
		r := httptest.NewRequest(http.MethodPost, "/api/session/"+id+path+"?platform=test", nil)
		r.SetPathValue("id", id)
		w := httptest.NewRecorder()
		handler(w, r)
		if w.Code != want {
			t.Errorf("%s = %d, want %d", path, w.Code, want)
		}
	}
}

func TestAsideSnapshotPagesAndBoundsLongConversations(t *testing.T) {
	srv, reg := newSessionsTestServer(t)
	var messages []db.Message
	var parts []db.Part
	for i := range 500 {
		m, p := message(fmt.Sprint("m", i), "assistant", fmt.Sprintf("line %03d", i))
		if i == 0 {
			m, p = message("m0", "user", "the original task")
		}
		messages, parts = append(messages, m), append(parts, p)
		data, _ := json.Marshal(map[string]any{"type": "tool", "tool": "bash", "state": map[string]any{"status": "completed", "input": map[string]string{"command": fmt.Sprint("cmd", i)}, "output": strings.Repeat("o", 5000)}})
		parts = append(parts, db.Part{ID: fmt.Sprint("t", i), MessageID: m.ID, Data: data})
	}
	reg.Register(&pagingFake{fakePlatform: &fakePlatform{PlatformID: "fake"}, messages: messages, parts: parts})
	got, err := srv.asideSnapshot(t.Context(), asides.Conversation{Root: asideRoot, Binding: asideRoot, Platform: "fake"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"the original task", "line 499", "cmd499", "Earlier history omitted: 297 messages.", "[excerpt]"} {
		if !strings.Contains(got.History, want) {
			t.Fatalf("history lacks %q", want)
		}
	}
	if len(got.History) > asideMinBytes || strings.Contains(got.History, "cmd400") {
		t.Fatalf("history has %d bytes", len(got.History))
	}
	// Live messages count toward the total, but no offset reaches them.
	origin, err := srv.asideOrigin(t.Context(), mustPlatform(t, reg, "fake"), sessionhandoff.Segment{}, asideRoot, asideOrigin, 503)
	if err != nil || len(origin.Messages) != asideOrigin || origin.Messages[0].ID != "m0" {
		t.Fatalf("origin = %+v, %v", origin, err)
	}
	if _, err := srv.asideSnapshot(t.Context(), asides.Conversation{Platform: "gone"}); err == nil {
		t.Fatal("read a disconnected platform")
	}
}

func mustPlatform(t *testing.T, reg *platforms.Registry, id platforms.ID) platforms.Platform {
	t.Helper()
	p, ok := reg.Get(id)
	if !ok {
		t.Fatalf("no platform %s", id)
	}
	return p
}

// A switch while the conversation is read would quote one part twice and ask
// the platform that was just left.
func TestAsideSnapshotRefusesAConcurrentSwitch(t *testing.T) {
	srv, reg := newSessionsTestServer(t)
	m, p := message("one", "user", "task")
	fake := newAsideFake(t, "old", asideRoot, []db.Message{m}, []db.Part{p})
	reg.Register(fake)
	c := asides.Conversation{Root: asideRoot, Binding: asideRoot, Platform: "old"}
	if _, err := srv.asideSnapshot(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.stateDB.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count) VALUES(?,0,?,'old',0,1),(?,1,?,'test',0,NULL)`, asideRoot, asideRoot, asideRoot, asideBinding); err != nil {
		t.Fatal(err)
	}
	var refusal *asides.Refusal
	if _, err := srv.asideSnapshot(t.Context(), c); !errors.As(err, &refusal) || refusal.Status != http.StatusConflict {
		t.Fatalf("snapshot across a switch: %v", err)
	}
}

func TestAsideUsesTheConversationsOwnModel(t *testing.T) {
	srv, reg := newSessionsTestServer(t)
	m, p := message("one", "assistant", "done")
	m.Data = json.RawMessage(`{"role":"assistant","providerID":"p","modelID":"used"}`)
	next, q := message("two", "user", "go on")
	reg.Register(newAsideFake(t, "fake", asideRoot, []db.Message{m, next}, []db.Part{p, q}))
	got, err := srv.asideSnapshot(t.Context(), asides.Conversation{Root: asideRoot, Binding: asideRoot, Platform: "fake"})
	if err != nil || got.Model != "p/used" {
		t.Fatalf("model = %q, %v", got.Model, err)
	}
}

type pagingFake struct {
	*fakePlatform
	messages []db.Message
	parts    []db.Part
}

func (f *pagingFake) Session(_ context.Context, _ string, limit, offset int) (*platforms.SessionDetail, error) {
	end := max(0, len(f.messages)-offset)
	page := f.messages[max(0, end-limit):end]
	in := map[string]bool{}
	for _, m := range page {
		in[m.ID] = true
	}
	out := &platforms.SessionDetail{Messages: append([]db.Message(nil), page...), TotalMessages: len(f.messages)}
	for _, p := range f.parts {
		if in[p.MessageID] {
			out.Parts = append(out.Parts, p)
		}
	}
	return out, nil
}

func TestAsidesWithoutStateDB(t *testing.T) {
	srv := New(nil, nil, "127.0.0.1:0", platforms.NewRegistry(), nil)
	if _, err := srv.RemoteAsides(t.Context(), "fake", asides.Request{}); err == nil {
		t.Fatal("answered without a database")
	}
}

// A switched conversation whose earlier part can't be read right now must not
// be answered from the rest as if that were everything.
func TestAsideSnapshotRefusesAPartialTranscript(t *testing.T) {
	srv, reg := newSessionsTestServer(t)
	m, p := message("two", "user", "continue here")
	reg.Register(newAsideFake(t, "old", asideRoot, nil, nil)) // its message is missing
	reg.Register(newAsideFake(t, "test", asideBinding, []db.Message{m}, []db.Part{p}))
	if _, err := srv.stateDB.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count) VALUES(?,0,?,'old',0,1),(?,1,?,'test',0,NULL)`, asideRoot, asideRoot, asideRoot, asideBinding); err != nil {
		t.Fatal(err)
	}
	a, err := srv.handoffModule().Active(t.Context(), asideRoot)
	if err != nil {
		t.Fatal(err)
	}
	_, err = srv.asideSnapshot(sessionhandoff.WithSegment(t.Context(), a), asides.Conversation{Root: asideRoot, Binding: asideBinding, Platform: "test"})
	var refusal *asides.Refusal
	if !errors.As(err, &refusal) || refusal.Status != http.StatusServiceUnavailable {
		t.Fatalf("snapshot = %v", err)
	}
}
