package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
)

type autoWorktreeOwner struct {
	hostsvc.Host
	request hostsvc.WorktreeSessionRequest
	inherit func(context.Context, hostsvc.WorktreeSessionRequest, string) bool
}

func (h *autoWorktreeOwner) RemoteID() string { return "machine" }

func (h *autoWorktreeOwner) CreateWorktreeSession(ctx context.Context, request hostsvc.WorktreeSessionRequest) (*hostsvc.WorktreeSessionResult, error) {
	h.request = request
	res := &hostsvc.WorktreeSessionResult{SessionID: "child", Branch: "fix-login-1234", WorktreePath: "/remote/worktree"}
	if request.InheritModel != "" && h.inherit != nil {
		res.InheritedModelApplied = h.inherit(ctx, request, res.WorktreePath)
	}
	return res, nil
}

// The first message rides on create-and-launch and is delivered to the
// owner's session server-side; a send failure is reported, not fatal.
func TestWorktreeCreateAndLaunchSendsFirstMessage(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "sent", true: "failed"}[fail], func(t *testing.T) {
			srv, reg := newSessionsTestServer(t)
			srv.hostRouter = hostsvc.NewRouter(nil)
			srv.hostRouter.RegisterRemote("machine", &autoWorktreeOwner{})
			var got platforms.SendMessageRequest
			reg.Register(&fakePlatform{
				PlatformID:  "r-machine:opencode",
				SessionList: []db.Session{mkSession("r-machine:opencode", "child", "t", 1)},
				SendMessageFn: func(req platforms.SendMessageRequest) error {
					got = req
					if fail {
						return errors.New("boom")
					}
					return nil
				},
			})
			body := `{"projectDir":"/remote/repo","remoteId":"machine","autoName":true,"prompt":"Fix login",` +
				`"send":{"message":"Fix login","agent":"build","images":[{"url":"data:x","mime":"image/png"}]}}`
			w := httptest.NewRecorder()
			srv.handleWorktreeCreateAndLaunch(w, httptest.NewRequest(http.MethodPost, "/api/worktree/create-and-launch", strings.NewReader(body)))
			if w.Code != http.StatusOK {
				t.Fatalf("status %d: %s", w.Code, w.Body.String())
			}
			if got.SessionID != "child" || got.Message != "Fix login" || got.Agent != "build" || len(got.Images) != 1 {
				t.Fatalf("send = %+v", got)
			}
			var resp struct {
				Sent bool   `json:"firstMessageSent"`
				Err  string `json:"firstMessageError"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
				t.Fatal(err)
			}
			if resp.Sent == fail || (resp.Err != "") != fail {
				t.Fatalf("response = %+v", resp)
			}
		})
	}
}
