package grok

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/conversationingest"
	"github.com/ocman/ocman/internal/statev2"
	"github.com/ocman/ocman/internal/testutil"
)

// Grok lists a session only after its first prompt. Until then, ocman's own
// record keeps the session from being imported as deleted.
func TestImportFollowsASessionStartedByOcman(t *testing.T) {
	control := testutil.ShortTempDir(t, "gkc-")
	t.Setenv("OCMAN_GROK_TEST_STATE", control)
	cfg := testConfig(t)
	store, err := statev2.Open(filepath.Join(cfg.DataDir, "statev2.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	calls := func(name string) int {
		data, err := os.ReadFile(filepath.Join(control, name))
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		return len(data)
	}
	set := func(name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(control, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	waitFor := func(what string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(20 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s", what)
			}
		}
	}
	polls := func() {
		t.Helper()
		lists := calls("lists")
		waitFor("more polls", func() bool { return calls("lists") >= lists+4 })
	}
	session := func() statev2.Session {
		t.Helper()
		instances, err := store.Instances(t.Context(), "owner", ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, instance := range instances {
			sessions, err := store.Sessions(t.Context(), instance.ID)
			if err != nil {
				t.Fatal(err)
			}
			if i := slices.IndexFunc(sessions, func(s statev2.Session) bool { return s.SessionID == managedID }); i >= 0 {
				return sessions[i]
			}
		}
		return statev2.Session{}
	}
	start := func() (stop func()) {
		t.Helper()
		p := fakeGrokIn(t, cfg, "signed-in")
		bindSession(t, p, `{"directory":"/work","created":7}`)
		m := conversationingest.NewModule(conversationingest.Deps{
			Store: store, OwnerID: "owner", PollInterval: 10 * time.Millisecond, Debounce: time.Millisecond,
			ReadTimeout: 10 * time.Second, VerifyInterval: time.Hour, BackfillDutyPercent: 100,
			Sources: []conversationingest.Source{{AdapterID: ID, Reader: p}},
			OnError: func(_, _, id string, err error) {
				if id == managedID {
					t.Errorf("import warned: %v", err)
				}
			},
		})
		if err := m.Start(t.Context()); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { defer close(done); m.Run(ctx) }()
		return func() { cancel(); <-done; p.Close() }
	}

	stop := start()
	defer func() { stop() }()
	waitFor("the new session", func() bool { return session().Revision > 0 })
	polls()
	if s := session(); s.SourceDeleted || s.Directory != "/work" || s.CreatedAt != 7 || calls("loads") != 1 {
		t.Fatalf("new session = %+v after %d loads", s, calls("loads"))
	}

	set("listed")
	waitFor("the first prompt", func() bool { return session().Title == "Prompted" })
	page, err := store.ReadConversation(t.Context(), session().Key, 10, 0)
	if err != nil || len(page.Messages) != 2 || page.Session.SourceDeleted {
		t.Fatalf("prompted session = %+v, %v", page, err)
	}

	set("deleted")
	if err := os.Remove(filepath.Join(control, "listed")); err != nil {
		t.Fatal(err)
	}
	waitFor("the deletion", func() bool { return session().SourceDeleted })
	loads, revision := calls("loads"), session().Revision
	polls()
	if calls("loads") != loads || session().Revision != revision {
		t.Fatalf("a deleted session is still read: %d loads, want %d", calls("loads"), loads)
	}

	// A restart checks it once more.
	stop()
	stop = start()
	waitFor("the check", func() bool { return calls("loads") > loads })
	polls()
	if s := session(); !s.SourceDeleted || s.Revision != revision || calls("loads") != loads+1 {
		t.Fatalf("after a restart: %+v, %d loads, want %d", s, calls("loads"), loads+1)
	}
}
