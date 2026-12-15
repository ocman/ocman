package server

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
)

func serveQuestionRoute(s *Server, method, target, body string) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/session/{id}/questions/{qid}", s.handleSessionQuestion)
	mux.HandleFunc("POST /api/session/{id}/questions/{qid}/reject", s.handleSessionQuestion)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(method, target, strings.NewReader(body)))
	return w
}

// Answering and rejecting a question reach the owning platform with the
// session and question IDs, and platform failures surface as errors.
func TestSessionQuestionAnswerAndReject(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	var answered []platforms.RespondQuestionRequest
	var rejected []platforms.RejectQuestionRequest
	var fail error
	reg.Register(&fakePlatform{PlatformID: "test",
		RespondQuestionFn: func(req platforms.RespondQuestionRequest) error { answered = append(answered, req); return fail },
		RejectQuestionFn:  func(req platforms.RejectQuestionRequest) error { rejected = append(rejected, req); return fail },
	})
	const base = "/api/session/ses_q1/questions/"

	if w := serveQuestionRoute(s, http.MethodPost, base+"que_1?platform=test", `{"answers":[["yes"]]}`); w.Code != http.StatusNoContent {
		t.Fatalf("answer: %d %s", w.Code, w.Body.String())
	}
	if len(answered) != 1 || answered[0].SessionID != "ses_q1" || answered[0].RequestID != "que_1" || answered[0].Answers[0][0] != "yes" {
		t.Fatalf("answered = %+v", answered)
	}
	if w := serveQuestionRoute(s, http.MethodPost, base+"que_1/reject?platform=test", ""); w.Code != http.StatusNoContent {
		t.Fatalf("reject: %d %s", w.Code, w.Body.String())
	}
	if len(rejected) != 1 || rejected[0].SessionID != "ses_q1" || rejected[0].RequestID != "que_1" {
		t.Fatalf("rejected = %+v", rejected)
	}

	if w := serveQuestionRoute(s, http.MethodPost, base+"que_1?platform=test", `{not json`); w.Code != http.StatusBadRequest {
		t.Fatalf("bad body: %d", w.Code)
	}
	if w := serveQuestionRoute(s, http.MethodPost, base+"bad%20id?platform=test", `{}`); w.Code != http.StatusBadRequest {
		t.Fatalf("bad question ID: %d", w.Code)
	}

	fail = errors.New("platform down")
	if w := serveQuestionRoute(s, http.MethodPost, base+"que_1?platform=test", `{"answers":[]}`); w.Code < 400 {
		t.Fatalf("failed answer: %d", w.Code)
	}
	if w := serveQuestionRoute(s, http.MethodPost, base+"que_1/reject?platform=test", ""); w.Code < 400 {
		t.Fatalf("failed reject: %d", w.Code)
	}
}
