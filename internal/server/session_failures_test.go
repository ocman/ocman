package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/remote"
	pb "github.com/ocman/ocman/internal/remote/proto"
	"github.com/ocman/ocman/internal/sessionfailure"
	"github.com/ocman/ocman/internal/state/statetest"
)

type namedFailurePlatform struct {
	*fakePlatformWithDetail
	sink platforms.SessionEventSink
}

func (p *namedFailurePlatform) SetSessionEventSink(sink platforms.SessionEventSink) { p.sink = sink }

func TestHandoffOldestEmptyActivationIncludesLateFailure(t *testing.T) {
	ctx := t.Context()
	store := statetest.Open(t, ModuleSchemas()...)
	reg := platforms.NewRegistry()
	p := &fakePlatformWithDetail{fakePlatform: fakePlatform{PlatformID: "opencode"}, detailSession: &db.Session{ID: "a"}}
	if err := reg.RegisterConnection("cnx_test", p); err != nil {
		t.Fatal(err)
	}
	s := New(nil, store, "", reg, nil)
	_, err := store.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count,failure_end_at) VALUES ('a',0,'a','cnx_test',0,0,100),('a',1,'b','other',0,NULL,0)`)
	if err != nil {
		t.Fatal(err)
	}
	s.recordOpenCodeTurnFailure(ctx, "cnx_test", []byte(`{"eventID":"failure","sessionID":"a","occurredAt":150,"error":{"message":"late failure"}}`))
	s.recordOpenCodeTurnFailure(ctx, "opencode", []byte(`{"eventID":"wrong","sessionID":"a","occurredAt":151,"error":{"message":"wrong connection"}}`))
	active, err := s.handoffModule().Active(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	d := &platforms.SessionDetail{Messages: []db.Message{{ID: "new", TimeCreated: 200, Data: json.RawMessage(`{"role":"user"}`)}}, TotalMessages: 1}
	if err := s.handoffModule().Merge(ctx, active, d, 1, 0, -1); err != nil {
		t.Fatal(err)
	}
	if d.TotalMessages != 1 || len(d.Messages) != 2 || len(d.Parts) != 1 || !strings.Contains(string(d.Parts[0].Data), "late failure") || d.Parts[0].MessageID != d.Messages[0].ID {
		t.Fatalf("oldest activation missing at exact page boundary: %+v", d)
	}
}

func TestHandoffFailureBeforeNativeGrowth(t *testing.T) {
	ctx := t.Context()
	store := statetest.Open(t, ModuleSchemas()...)
	s := New(nil, store, "", platforms.NewRegistry(), nil)
	_, err := store.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count,failure_start_at,failure_end_at) VALUES
	 ('a',0,'a','opencode',0,1,0,100),('a',1,'b','other',0,1,0,10),('a',2,'a','opencode',1,NULL,100,0)`)
	if err != nil {
		t.Fatal(err)
	}
	s.recordOpenCodeTurnFailure(ctx, "opencode", []byte(`{"eventID":"failure","sessionID":"a","occurredAt":150,"error":{"message":"early failure"}}`))
	d := &platforms.SessionDetail{Messages: []db.Message{{ID: "next", TimeCreated: 200, Data: json.RawMessage(`{"role":"user"}`)}}, TotalMessages: 2}
	s.EnrichRemoteSessionDetail(ctx, "opencode", "a", d)
	if len(d.Messages) != 1 {
		t.Fatal("expected owner page to start after the failure")
	}
	active, err := s.handoffModule().Active(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.handoffModule().Merge(ctx, active, d, 1, 0, -1); err != nil {
		t.Fatal(err)
	}
	if len(d.Messages) != 2 || len(d.Parts) != 1 || !strings.Contains(string(d.Parts[0].Data), "early failure") || d.Parts[0].MessageID != d.Messages[0].ID {
		t.Fatalf("early failure missing after growth: %+v", d)
	}
}

func TestTurnFailureHistoryUsesNamedConnection(t *testing.T) {
	const id = "named-session"
	const route = "cnx_test"
	ctx := t.Context()
	for _, kind := range []platforms.ID{"opencode", "claudecode"} {
		t.Run(string(kind), func(t *testing.T) {
			reg := platforms.NewRegistry()
			p := &namedFailurePlatform{fakePlatformWithDetail: &fakePlatformWithDetail{fakePlatform: fakePlatform{PlatformID: string(kind)}, detailSession: &db.Session{ID: id}}}
			if err := reg.RegisterConnection(route, p); err != nil {
				t.Fatal(err)
			}
			s := New(nil, statetest.Open(t, ModuleSchemas()...), "", reg, nil)
			if kind == "opencode" {
				s.recordOpenCodeTurnFailure(ctx, route, []byte(`{"eventID":"failure","sessionID":"named-session","occurredAt":150,"error":{"message":"named failure"}}`))
			} else if err := p.sink.OnTurnFailure(ctx, string(kind), sessionfailure.Failure{EventID: "failure", SessionID: id, OccurredAt: 150, Message: "named failure"}); err != nil {
				t.Fatal(err)
			}
			// Plugins name the session by its connection; the failure is found there.
			if got, err := s.sessionTurnFailures(ctx, route, id, 100); err != nil || len(got) != 1 || got[0].Message != "named failure" {
				t.Fatalf("plugin turn failures = %+v %v", got, err)
			}
			if got, err := s.sessionTurnFailures(ctx, "r-owner:"+string(kind), id, 100); err != nil || len(got) != 0 {
				t.Fatalf("remote session read this machine's failures: %+v %v", got, err)
			}
			r := httptest.NewRequest(http.MethodGet, "/api/session/"+id+"?platform="+route, nil)
			r.SetPathValue("id", id)
			w := httptest.NewRecorder()
			s.handleSession(w, r)
			if w.Code != 200 || !strings.Contains(w.Body.String(), `"text":"named failure"`) {
				t.Fatalf("local history (%d): %s", w.Code, w.Body)
			}
			owner := remote.NewServer(reg, nil, "owner", "test").UseSessionEnricher(s.EnrichRemoteSessionDetail)
			resp, err := owner.Session(ctx, &pb.SessionReq{Platform: route, SessionId: id})
			if err != nil || !strings.Contains(string(resp.GetPayload()), `"text":"named failure"`) {
				t.Fatalf("owner RPC history: %v %v", resp, err)
			}
		})
	}
}

func TestTurnFailureHistory(t *testing.T) {
	for _, platform := range []string{"opencode", "claudecode", "codex", "antigravity"} {
		t.Run(platform, func(t *testing.T) {
			ctx := t.Context()
			store := statetest.Open(t)
			s := &Server{stateDB: store, historyCommits: newHistoryCommits()}
			commits, stop := s.historyCommits.subscribe("session")
			defer stop()
			raw := []byte(`{"eventID":"failure","sessionID":"session","occurredAt":150,"error":{"name":"AuthError","data":{"message":"Token refresh failed: 400\nprivate stack","statusCode":400,"responseBody":"private"}}}`)
			for range 2 {
				if platform == "opencode" {
					s.recordOpenCodeTurnFailure(ctx, platform, raw)
				} else {
					f, ok := sessionfailure.Parse(raw)
					if !ok {
						t.Fatal("could not parse test error")
					}
					if err := s.sessionEventSink().OnTurnFailure(ctx, platform, f); err != nil {
						t.Fatal(err)
					}
				}
			}
			select {
			case <-commits:
			default:
				t.Fatal("failure did not invalidate open history")
			}
			// No stream or live platform is needed to read the error after reload.
			detail := &platforms.SessionDetail{Messages: []db.Message{
				{ID: "prompt", TimeCreated: 100, Data: json.RawMessage(`{"role":"user"}`)},
				{ID: "next", TimeCreated: 200, Data: json.RawMessage(`{"role":"user"}`)},
			}, TotalMessages: 2}
			s.injectTurnFailures(ctx, platform, "session", detail)
			if len(detail.Messages) != 3 || len(detail.Parts) != 1 || detail.TotalMessages != 2 || detail.Messages[1].ID != detail.Parts[0].MessageID {
				t.Fatalf("expected one diagnostic between prompts, without changing pagination: %+v", detail)
			}
			if text := string(detail.Parts[0].Data); !strings.Contains(text, `"text":"Token refresh failed: 400"`) || strings.Contains(text, "private") {
				t.Fatalf("unexpected failure details: %s", text)
			}
			other := &platforms.SessionDetail{}
			s.injectTurnFailures(ctx, "other", "session", other)
			if len(other.Messages) != 0 {
				t.Fatal("failure leaked across platform identities")
			}
		})
	}
}
