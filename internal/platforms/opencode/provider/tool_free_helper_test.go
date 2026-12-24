package opencode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/platformtest"
)

// fakeHelperServer is an OpenCode v2 server that keeps sessions like the real
// one: rules arrive at creation, and events and status cover every session.
type fakeHelperServer struct {
	scenario platformtest.HelperScenario
	// permissions replaces the stored rules in the create response.
	permissions string
	// stuck keeps an interrupt open; keep refuses to delete.
	stuck, keep bool

	mu       sync.Mutex
	sessions map[string]bool // id -> running
	rules    map[string]string
	prompts  []string
	watchers []chan string
}

func (s *fakeHelperServer) emit(typ, id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, w := range s.watchers {
		w <- fmt.Sprintf("data: {\"type\":%q,\"data\":{\"sessionID\":%q}}\n\n", typ, id)
	}
}

func (s *fakeHelperServer) serve(w http.ResponseWriter, r *http.Request) bool {
	id, action, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/api/session/"), "/")
	id = strings.TrimPrefix(id, "/")
	switch {
	case r.URL.Path == "/api/event":
		events := make(chan string, 100)
		s.mu.Lock()
		s.watchers = append(s.watchers, events)
		s.mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		for {
			select {
			case <-r.Context().Done():
				return true
			case event := <-events:
				_, _ = io.WriteString(w, event)
				w.(http.Flusher).Flush()
			}
		}
	case r.URL.Path == "/api/debug/location":
		writeJSONBody(w, `[]`)
	case r.URL.Path == "/api/session/active":
		s.mu.Lock()
		active := map[string]any{"ses_user": map[string]any{}}
		for id, running := range s.sessions {
			if running {
				active[id] = map[string]any{}
			}
		}
		s.mu.Unlock()
		body, _ := json.Marshal(map[string]any{"data": active})
		writeJSONBody(w, string(body))
	case r.Method == http.MethodPost && r.URL.Path == "/api/session":
		s.create(w, r)
	case strings.HasPrefix(r.URL.Path, "/api/experimental/session/"):
		writeJSONBody(w, `{}`)
	case action == "prompt":
		s.mu.Lock()
		s.prompts = append(s.prompts, "prompt")
		s.sessions[id] = s.scenario == platformtest.HelperHangs
		s.mu.Unlock()
		s.emit("session.execution.started", id)
		s.emit("session.execution.started", "ses_user")
		writeJSONBody(w, `{"data":{"id":"msg_0"}}`)
	case action == "message":
		writeJSONBody(w, `{"data":[`+s.reply()+`]}`)
	case action == "interrupt" && s.stuck:
		<-r.Context().Done()
	case r.Method == http.MethodDelete && s.keep:
		http.Error(w, "disk full", http.StatusInternalServerError)
	case action == "interrupt":
		s.mu.Lock()
		s.sessions[id] = false
		s.mu.Unlock()
		writeJSONBody(w, `{}`)
	case r.Method == http.MethodDelete:
		s.mu.Lock()
		_, found := s.sessions[id]
		delete(s.sessions, id)
		s.mu.Unlock()
		if !found {
			http.NotFound(w, r)
			return true
		}
		s.emit("session.deleted", id)
		writeJSONBody(w, `{}`)
	case r.Method == http.MethodGet && action == "":
		writeJSONBody(w, `{"data":{"id":"`+id+`","agent":"build"}}`)
	default:
		writeJSONBody(w, `{}`)
	}
	return true
}

func (s *fakeHelperServer) create(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID          string          `json:"id"`
		Permissions json.RawMessage `json:"permissions"`
	}
	raw, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(raw, &in)
	s.mu.Lock()
	s.sessions[in.ID] = false
	s.rules[in.ID] = string(raw)
	s.mu.Unlock()
	s.emit("session.created", in.ID)
	permissions := in.Permissions
	if s.permissions != "" {
		permissions = json.RawMessage(s.permissions)
	}
	body, _ := json.Marshal(map[string]any{"data": map[string]any{"id": in.ID, "permissions": permissions}})
	writeJSONBody(w, string(body))
}

func (s *fakeHelperServer) reply() string {
	content, failure := `{"type":"text","text":"`+platformtest.HelperAnswer+`"}`, ""
	switch s.scenario {
	case platformtest.HelperUsesTool:
		content = `{"type":"tool","id":"call","name":"shell","state":{"status":"completed","input":{}}},` + content
	case platformtest.HelperFails:
		content, failure = "", `,"error":{"type":"provider","message":"`+platformtest.HelperFailure+`"}`
	}
	return `{"id":"msg_1","type":"assistant","model":{"providerID":"test","id":"model"},"time":{"created":1,"completed":2},"finish":"stop","cost":0.25,
		"tokens":{"input":11,"output":3,"reasoning":1,"cache":{"read":5,"write":0}},"content":[` + content + `]` + failure + `}`
}

type portHelper struct {
	*httpState
	port string
}

func (p portHelper) RunToolFreeHelper(ctx context.Context, req platforms.ToolFreeHelperRequest) (*platforms.ToolFreeHelperResult, error) {
	return p.httpState.RunToolFreeHelper(ctx, p.port, req)
}

func (p portHelper) CleanToolFreeHelper(ctx context.Context, id string) error {
	return p.httpState.CleanToolFreeHelper(ctx, p.port, id)
}

func startHelperServer(t *testing.T, scenario platformtest.HelperScenario) (*fakeHelperServer, *v2Fake) {
	s := &fakeHelperServer{scenario: scenario, sessions: map[string]bool{}, rules: map[string]string{}}
	return s, newHelperFake(t, s)
}

func newHelperFake(t *testing.T, s *fakeHelperServer) *v2Fake {
	if s.scenario != platformtest.HelperUnenforced {
		return newV2Fake(t, true, s.serve)
	}
	// An older server speaks the first API and says nothing about rules.
	return newV2Fake(t, false, func(w http.ResponseWriter, r *http.Request) bool {
		id := strings.TrimPrefix(r.URL.Path, "/session/")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/session":
			s.create(w, r)
		case r.Method == http.MethodDelete:
			s.mu.Lock()
			delete(s.sessions, id)
			s.mu.Unlock()
			writeJSONBody(w, `true`)
		default:
			writeJSONBody(w, `{}`)
		}
		return true
	})
}

func TestToolFreeHelperConformance(t *testing.T) {
	platformtest.ToolFreeHelperConformance(t, func(t *testing.T, scenario platformtest.HelperScenario) platformtest.HelperHarness {
		s, f := startHelperServer(t, scenario)
		observed := &lockedBuffer{}
		if scenario != platformtest.HelperUnenforced {
			watchHelperEvents(t, f.Port(), observed)
		}
		return platformtest.HelperHarness{Helper: portHelper{legacyHTTP(), f.Port()}, Directory: "/repo", Model: "test/model", Control: `"ses_user"`,
			Prompts: func() []string {
				var out []string
				f.mu.Lock()
				defer f.mu.Unlock()
				for _, hit := range f.hits {
					if text, ok := hit.body["text"].(string); ok && strings.HasSuffix(hit.path, "/prompt") {
						out = append(out, text)
					}
				}
				return out
			},
			Alive: func() (out []string) {
				s.mu.Lock()
				defer s.mu.Unlock()
				for id := range s.sessions {
					out = append(out, id)
				}
				return out
			},
			Running: func() (out []string) {
				s.mu.Lock()
				defer s.mu.Unlock()
				for id, running := range s.sessions {
					if running {
						out = append(out, id)
					}
				}
				return out
			},
			Observed: func() string {
				status, err := legacyHTTP().getJSON(t.Context(), f.Port(), "/session/status")
				if err != nil {
					t.Error(err)
				}
				if scenario != platformtest.HelperUnenforced && !strings.Contains(string(status), `"ses_user"`) {
					t.Errorf("the status lacks the user's own session: %s", status)
				}
				return observed.String() + string(status)
			},
		}
	})
}

func TestToolFreeHelperDeniesEveryTool(t *testing.T) {
	s, f := startHelperServer(t, platformtest.HelperAnswers)
	helper := portHelper{legacyHTTP(), f.Port()}
	result, err := helper.RunToolFreeHelper(t.Context(), platforms.ToolFreeHelperRequest{ID: platforms.NewHelperID(), Directory: "/repo", Model: "test/model", Prompt: "q"})
	if err != nil {
		t.Fatal(err)
	}
	if u := result.Usage[0]; u.Provider != "test" || u.Model != "model" || u.Cost != 0.25 || u.TokensReasoning != 1 || u.TokensCacheRead != 5 {
		t.Fatalf("usage = %+v", u)
	}
	for id, body := range s.rules {
		var created struct {
			Permissions []map[string]string `json:"permissions"`
			Location    struct{ Directory string }
			Model       struct{ ProviderID, ID string }
		}
		if err := json.Unmarshal([]byte(body), &created); err != nil {
			t.Fatal(err)
		}
		if len(created.Permissions) != 1 || created.Permissions[0]["action"] != "*" || created.Permissions[0]["resource"] != "*" || created.Permissions[0]["effect"] != "deny" {
			t.Fatalf("%s can use tools: %s", id, body)
		}
		if created.Location.Directory != "/repo" || created.Model.ID != "model" {
			t.Fatalf("wrong place or model: %s", body)
		}
	}
	for _, req := range []platforms.ToolFreeHelperRequest{{ID: "ses_user"}, {ID: platforms.NewHelperID(), Model: "bare"}} {
		if _, err := helper.RunToolFreeHelper(t.Context(), req); err == nil {
			t.Fatalf("accepted %+v", req)
		}
	}
	if err := helper.CleanToolFreeHelper(t.Context(), "ses_user"); err == nil {
		t.Fatal("cleanup accepted a user's session")
	}
}

func TestToolFreeHelperNeedsTheServersOwnDenial(t *testing.T) {
	for _, permissions := range []string{`null`, `[]`, `[{"action":"read","resource":"*","effect":"deny"}]`,
		`[{"action":"*","resource":"*","effect":"deny"},{"action":"read","resource":"*","effect":"allow"}]`} {
		s, f := startHelperServer(t, platformtest.HelperAnswers)
		s.permissions = permissions
		_, err := portHelper{legacyHTTP(), f.Port()}.RunToolFreeHelper(t.Context(), platforms.ToolFreeHelperRequest{ID: platforms.NewHelperID(), Prompt: "q"})
		if !errors.Is(err, platforms.ErrUnsupported) || len(s.prompts) != 0 || len(s.sessions) != 0 {
			t.Fatalf("%s: %v, prompts %v, sessions %v", permissions, err, s.prompts, s.sessions)
		}
	}
}

func TestToolFreeHelperReportsAFailedCleanupWithItsAnswer(t *testing.T) {
	s, f := startHelperServer(t, platformtest.HelperAnswers)
	s.keep = true
	result, err := portHelper{legacyHTTP(), f.Port()}.RunToolFreeHelper(t.Context(), platforms.ToolFreeHelperRequest{ID: platforms.NewHelperID(), Prompt: "q"})
	if !errors.Is(err, platforms.ErrHelperNotCleaned) || result == nil || result.Text != platformtest.HelperAnswer || len(result.Usage) != 1 {
		t.Fatalf("result = %+v, %v", result, err)
	}
}

func TestToolFreeHelperIsDeletedWhenStoppingItHangs(t *testing.T) {
	s, f := startHelperServer(t, platformtest.HelperAnswers)
	s.stuck = true
	if _, err := (portHelper{legacyHTTP(), f.Port()}).RunToolFreeHelper(t.Context(), platforms.ToolFreeHelperRequest{ID: platforms.NewHelperID(), Prompt: "q"}); err != nil {
		t.Fatal(err)
	}
	if s.mu.Lock(); len(s.sessions) != 0 {
		t.Errorf("sessions left: %v", s.sessions)
	}
	s.mu.Unlock()
}

type lockedBuffer struct {
	mu  sync.Mutex
	out strings.Builder
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.out.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.out.String()
}

// watchHelperEvents follows the event stream like ocman's watcher does.
func watchHelperEvents(t *testing.T, port string, out io.Writer) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:"+port+"/global/event", nil)
	done, connected := make(chan struct{}), make(chan error, 1)
	go func() {
		defer close(done)
		resp, err := openCodeLLMClient.Do(req)
		connected <- err
		if err != nil {
			return
		}
		defer resp.Body.Close()
		_, _ = io.Copy(out, resp.Body)
	}()
	if err := <-connected; err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("event stream did not end")
		}
	})
}

// Stopping can hang while the stored usage is still readable.
func TestStoppedToolFreeHelperReportsItsUsage(t *testing.T) {
	s, f := startHelperServer(t, platformtest.HelperHangs)
	s.stuck = true
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		for ctx.Err() == nil {
			s.mu.Lock()
			asked := len(s.prompts) > 0
			s.mu.Unlock()
			if asked {
				cancel()
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	result, err := portHelper{legacyHTTP(), f.Port()}.RunToolFreeHelper(ctx, platforms.ToolFreeHelperRequest{ID: platforms.NewHelperID(), Prompt: "q"})
	if !errors.Is(err, context.Canceled) || result == nil || result.Text != "" || len(result.Usage) != 1 || result.Usage[0].TokensInput != 11 || result.Usage[0].Cost != 0.25 {
		t.Fatalf("result = %+v, %v", result, err)
	}
}
