package server

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessionfailure"
	"github.com/ocman/ocman/internal/state/statetest"
)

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
