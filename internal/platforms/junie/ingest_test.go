package junie

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/conversationingest"
	"github.com/ocman/ocman/internal/statev2"
)

// Junie lists a session only after its first prompt. Until then, ocman's own
// record keeps the session from being imported as deleted.
func TestImportFollowsASessionStartedByOcman(t *testing.T) {
	cfg := testConfig(t)
	store, err := statev2.Open(filepath.Join(cfg.DataDir, "statev2.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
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
	polls := func() {
		t.Helper()
		before := len(lines(t, cfg.Root, "lists"))
		eventually(t, "more polls", func() bool { return len(lines(t, cfg.Root, "lists")) >= before+4 })
	}

	p := fakeJunie(t, cfg)
	bindSession(t, p, `{"directory":"/work","created":7}`)
	dir := filepath.Join(cfg.Root, "sessions", managedID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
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
	defer func() { cancel(); <-done }()

	eventually(t, "the new session", func() bool { return session().Revision > 0 })
	polls()
	if s := session(); s.SourceDeleted || s.Directory != "/work" || s.CreatedAt != 7 || len(lines(t, cfg.Root, "loads")) != 1 {
		t.Fatalf("new session = %+v", s)
	}
	addTurn(cfg.Root, managedID, "hi")
	eventually(t, "the first prompt", func() bool { return session().Title == "Started in the CLI" })
	if page, err := store.ReadConversation(t.Context(), session().Key, 10, 0); err != nil || len(page.Messages) != 2 {
		t.Fatalf("prompted session = %+v, %v", page, err)
	}

	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the deletion", func() bool { return session().SourceDeleted })
	revision := session().Revision
	polls()
	if _, err := os.Stat(dir); !os.IsNotExist(err) || session().Revision != revision {
		t.Fatalf("a deleted session is still read: %v", err)
	}
}
