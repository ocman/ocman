package server

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

type gitIdentityPlatform struct {
	*fakePlatform
	identity db.Session
	found    bool
}

func (p *gitIdentityPlatform) CachedSession(string) (db.Session, bool) {
	return p.identity, p.found
}

const gitPushFrame = "data: " + `{"type":"message.part.updated","properties":{"part":{"id":"p","sessionID":"s1","messageID":"m","type":"tool","tool":"bash","state":{"status":"completed","input":{"command":"git push"}}}}}` + "\n\n"

func TestRemoteConversationSourceBroadcastsGitHintAndPreservesRawEvent(t *testing.T) {
	reg := platforms.NewRegistry()
	adapter := &gitIdentityPlatform{fakePlatform: &fakePlatform{PlatformID: "r-box:opencode", ProxyEventsFn: func(_ context.Context, _ string, w io.Writer, _ func()) error {
		_, err := io.WriteString(w, gitPushFrame)
		return err
	}}, identity: db.Session{RemoteID: "box", ProjectID: "p", Directory: "/repo"}, found: true}
	reg.Register(adapter)
	srv := &Server{registry: reg, broadcastHub: newBroadcastHub()}
	sub, unsubscribe := srv.broadcastHub.subscribe()
	defer unsubscribe()
	var raw strings.Builder
	if err := srv.proxyConversationSource(t.Context(), "s1", adapter, &raw, io.Discard, nil); err != nil {
		t.Fatal(err)
	}
	if raw.String() != gitPushFrame {
		t.Fatalf("raw stream changed: %q", raw.String())
	}
	select {
	case ev := <-sub.ch:
		var payload map[string]string
		_ = json.Unmarshal(ev.data, &payload)
		if ev.event != "ocman.git.command" || payload["remoteId"] != "box" || payload["action"] != "push" {
			t.Fatalf("event = %s %s", ev.event, ev.data)
		}
	default:
		t.Fatal("git hint missing")
	}
}

func TestBroadcastGitCommand(t *testing.T) {
	for _, tc := range []struct {
		name, owner, action string
		missing, fail       bool
	}{
		{name: "local", action: "commit"},
		{name: "remote", owner: "box", action: "push"},
		{name: "unknown session", action: "push", missing: true},
		{name: "adapter without cached identity", action: "push", fail: true},
		{name: "other action", action: "status"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg := platforms.NewRegistry()
			id := "fake"
			if tc.owner != "" {
				id = "r-" + tc.owner + ":opencode"
			}
			if tc.fail {
				reg.Register(&fakePlatform{PlatformID: id})
			} else {
				reg.Register(&gitIdentityPlatform{fakePlatform: &fakePlatform{PlatformID: id}, found: !tc.missing,
					identity: db.Session{ID: "s1", Directory: "/repo", ProjectID: "project", RemoteID: tc.owner}})
			}
			srv := &Server{registry: reg, broadcastHub: newBroadcastHub()}
			sub, unsubscribe := srv.broadcastHub.subscribe()
			defer unsubscribe()
			srv.broadcastGitCommand(t.Context(), id, "s1", tc.action)
			if tc.missing || tc.fail || tc.action == "status" {
				select {
				case ev := <-sub.ch:
					t.Fatalf("unexpected event: %s", ev.event)
				default:
				}
				return
			}
			ev := <-sub.ch
			var payload map[string]string
			if err := json.Unmarshal(ev.data, &payload); err != nil {
				t.Fatal(err)
			}
			owner := tc.owner
			if owner == "" {
				owner = "local"
			}
			if ev.event != "ocman.git.command" || payload["remoteId"] != owner || payload["projectId"] != "project" || payload["action"] != tc.action || payload["sessionID"] != "s1" || payload["directory"] != "/repo" {
				t.Fatalf("unexpected event: %s %s", ev.event, ev.data)
			}
		})
	}
}

func TestBroadcastGitCommandLocalDatabase(t *testing.T) {
	srv, raw := testServerWithRawDB(t)
	if _, err := raw.Exec(`INSERT INTO session (id, directory, project_id) VALUES ('s1', '/repo', 'p')`); err != nil {
		t.Fatal(err)
	}
	ingestRaw(t, srv, 1)
	srv.broadcastHub = newBroadcastHub()
	sub, unsubscribe := srv.broadcastHub.subscribe()
	defer unsubscribe()
	srv.broadcastGitCommand(t.Context(), "opencode", canonicalID(t, srv, "s1"), "push")
	var ev broadcastEvent
	select {
	case ev = <-sub.ch:
	case <-time.After(5 * time.Second):
		t.Fatal("no git command event")
	}
	var payload map[string]string
	if err := json.Unmarshal(ev.data, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["remoteId"] != "local" || payload["projectId"] != "p" {
		t.Fatalf("payload = %v", payload)
	}
	srv.broadcastGitCommand(t.Context(), "opencode", "missing", "push")
	srv.broadcastGitCommand(t.Context(), "opencode", "", "push")
	select {
	case ev := <-sub.ch:
		t.Fatalf("unexpected event: %s", ev.event)
	default:
	}
}
