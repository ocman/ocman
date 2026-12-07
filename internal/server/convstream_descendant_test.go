package server

import (
	"context"
	"fmt"
	"testing"

	"github.com/ocman/ocman/internal/convstream"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

type descendantPlatform struct {
	fakePlatform
	rows         map[string]db.Session
	summaryCalls int
}

func (p *descendantPlatform) SessionSummary(_ context.Context, id string) (*db.Session, error) {
	p.summaryCalls++
	return p.SessionMetadata(context.Background(), id)
}

func (p *descendantPlatform) SessionMetadata(_ context.Context, id string) (*db.Session, error) {
	row, ok := p.rows[id]
	if !ok {
		return nil, platforms.ErrNotFound
	}
	return &row, nil
}

func TestConversationDescendantRejectsCyclesMismatchedIDsAndDeepChains(t *testing.T) {
	srv, reg := newSessionsTestServer(t)
	p := &descendantPlatform{fakePlatform: fakePlatform{PlatformID: "opencode"}, rows: map[string]db.Session{
		"cycle-a": {ID: "cycle-a", ParentID: "cycle-b"}, "cycle-b": {ID: "cycle-b", ParentID: "cycle-a"},
		"mismatch": {ID: "different", ParentID: "root"},
	}}
	for i := range 257 {
		p.rows[fmt.Sprint(i)] = db.Session{ID: fmt.Sprint(i), ParentID: fmt.Sprint(i + 1)}
	}
	p.rows["257"] = db.Session{ID: "257", ParentID: "root"}
	reg.Register(p)
	for _, child := range []string{"cycle-a", "mismatch", "0", "missing"} {
		if srv.isDescendantSession(t.Context(), convstream.Key{Platform: "opencode", SessionID: "root"}, child) {
			t.Fatalf("accepted %s", child)
		}
	}
	if p.summaryCalls != 0 {
		t.Fatalf("accounting reads: %d", p.summaryCalls)
	}
}

func TestConversationDescendantUsesRemoteOwner(t *testing.T) {
	srv, reg := newSessionsTestServer(t)
	reg.Register(&descendantPlatform{fakePlatform: fakePlatform{PlatformID: "r-box:opencode"}, rows: map[string]db.Session{
		"child": {ID: "child", ParentID: "middle"}, "middle": {ID: "middle", ParentID: "root"},
	}})
	if !srv.isDescendantSession(t.Context(), convstream.Key{Platform: "r-box:opencode", SessionID: "root"}, "child") {
		t.Fatal("remote descendant absent from local DB was rejected")
	}
	for _, child := range []string{"unknown", "middle", "child"} {
		if srv.isDescendantSession(t.Context(), convstream.Key{Platform: "r-box:opencode", SessionID: "other"}, child) {
			t.Fatalf("unrelated %s accepted", child)
		}
	}
}
