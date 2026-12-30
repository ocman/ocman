package prworkflow

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"

	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/forge/forgehttp"
	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/platforms"
)

func TestLinkFailureNamesTargetWithoutForgeText(t *testing.T) {
	oldHooks := log.StandardLogger().ReplaceHooks(make(log.LevelHooks))
	t.Cleanup(func() { log.StandardLogger().ReplaceHooks(oldHooks) })
	hook := logtest.NewGlobal()
	for _, tc := range []struct {
		name string
		err  error
		want log.Fields
	}{
		{"http status", &forgehttp.ResponseError{Status: 403}, log.Fields{"cause": "http_status", "upstream_status": 403, log.ErrorKey: forge.ErrUnauthenticated}},
		{"unknown text", errors.New("https://user:SECRET@forge/x failed"), log.Fields{"cause": "other", log.ErrorKey: nil}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := newFixture(t)
			x.f.err = tc.err
			hook.Reset()
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"action":"link","remote":"origin","number":42}`))
			req.SetPathValue("id", "s1")
			x.m.change(httpx.WithRequestLog(t.Context(), rec), req)
			entry := hook.LastEntry()
			if rec.Code != http.StatusBadGateway || entry == nil || entry.Message != "linking PR" {
				t.Fatalf("response = %d, entry = %+v", rec.Code, entry)
			}
			tc.want["session_id"], tc.want["platform"], tc.want["number"], tc.want["git_remote"] = "s1", "r-box:opencode", 42, "origin"
			for key, value := range tc.want {
				if entry.Data[key] != value {
					t.Errorf("%s = %v, want %v", key, entry.Data[key], value)
				}
			}
			if text, _ := entry.String(); strings.Contains(text, "SECRET") {
				t.Errorf("forge text logged: %s", text)
			}
		})
	}
}

func TestLinkFailureOmitsUnresolvedInput(t *testing.T) {
	oldHooks := log.StandardLogger().ReplaceHooks(make(log.LevelHooks))
	t.Cleanup(func() { log.StandardLogger().ReplaceHooks(oldHooks) })
	hook := logtest.NewGlobal()
	x := newFixture(t)
	for _, body := range []string{
		`{"action":"link","remote":"https://user:SECRET@forge/x","number":42}`,
		`{"action":"link","host":"user:SECRET@forge","repo":"a/b","number":42}`,
		`{"action":"SECRET","host":"SECRET","repo":"SECRET","number":42}`,
	} {
		w := httpx.WithRequestLog(t.Context(), httptest.NewRecorder())
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		req.SetPathValue("id", "s1")
		x.m.change(w, req)
		// The request's own failure line carries every recorded field.
		httpx.LogEntry(w).Warn("request failed")
	}
	if len(hook.AllEntries()) < 4 {
		t.Fatalf("entries = %v", hook.AllEntries())
	}
	for _, entry := range hook.AllEntries() {
		if text, _ := entry.String(); strings.Contains(text, "SECRET") {
			t.Errorf("caller input logged: %s", text)
		}
	}
}

func TestOwnerFailureNamesTheRequest(t *testing.T) {
	oldHooks := log.StandardLogger().ReplaceHooks(make(log.LevelHooks))
	t.Cleanup(func() { log.StandardLogger().ReplaceHooks(oldHooks) })
	log.AddHook(httpx.LogContextHook{})
	hook := logtest.NewGlobal()
	x := newFixture(t)
	x.f.err = errors.New("failed")
	// A hub's request ID reaches the owner in the call's context.
	ctx := httpx.WithRequestID(t.Context(), "abc123def456")
	x.m.Operation(ctx, "opencode", platforms.PullRequestRequest{
		Operation: "change", SessionID: "s1", Body: []byte(`{"action":"link","remote":"origin","number":42}`),
	})
	for _, entry := range hook.AllEntries() {
		if entry.Message == "linking PR" {
			if entry.Data["request_id"] != "abc123def456" {
				t.Fatalf("fields = %v", entry.Data)
			}
			return
		}
	}
	t.Fatal("the failure was not logged")
}
