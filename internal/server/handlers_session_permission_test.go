package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
)

func TestSessionPermissionRepliesDirectly(t *testing.T) {
	for _, tt := range []struct {
		reply      string
		wantReply  bool
		wantStatus int
	}{
		{"once", true, http.StatusNoContent},
		{"always", true, http.StatusNoContent},
		{"reject", true, http.StatusNoContent},
		{"maybe", false, http.StatusBadRequest},
	} {
		t.Run(tt.reply, func(t *testing.T) {
			lists := 0
			var replied platforms.RespondPermissionRequest
			platform := &fakePlatform{PlatformID: "fake"}
			platform.ListPermissionsFn = func(string) ([]platforms.LivePrompt, error) {
				lists++
				return []platforms.LivePrompt{{"id": "permission-1", "permission": "external_directory", "patterns": []any{"/outside"}}}, nil
			}
			platform.RespondPermissionFn = func(req platforms.RespondPermissionRequest) error { replied = req; return nil }
			srv := newPermissionRulesTestServer(t, platform)
			mux, err := srv.routes()
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodPost, "/api/session/sess-1/permissions/permission-1?platform=fake", strings.NewReader(`{"reply":"`+tt.reply+`"}`))
			req.RemoteAddr = "127.0.0.1:1"
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
			}
			if lists != 0 {
				t.Fatalf("listed permissions %d times", lists)
			}
			if (replied.PermissionID != "") != tt.wantReply || (tt.wantReply && replied.Reply != tt.reply) {
				t.Fatalf("reply = %#v, want direct=%v", replied, tt.wantReply)
			}
		})
	}
}
