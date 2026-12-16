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
