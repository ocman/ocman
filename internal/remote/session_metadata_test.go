package remote

import (
	"context"
	"errors"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessioncatalog"
)

type metadataFakePlatform struct {
	*summaryFakePlatform
	summaryCalls int
}

func (f *metadataFakePlatform) SessionMetadata(ctx context.Context, id string) (*db.Session, error) {
	return f.summaryFakePlatform.SessionSummary(ctx, id)
}

func (f *metadataFakePlatform) SessionSummary(ctx context.Context, id string) (*db.Session, error) {
	f.summaryCalls++
	return f.summaryFakePlatform.SessionSummary(ctx, id)
}

func TestRemoteAncestorMetadataAvoidsSummary(t *testing.T) {
	fp := &metadataFakePlatform{summaryFakePlatform: &summaryFakePlatform{fakePlatform: &fakePlatform{id: "opencode"}, row: db.Session{ID: testSessionID, ParentID: testChildID}}}
	reg := platforms.NewRegistry()
	reg.Register(fp)
	conn := NewRemoteConn(startRealRemote(t, "tok", "rid", reg), "tok")
	if err := conn.Connect(t.Context()); err != nil {
		t.Fatal(err)
	}
	rp := newRemotePlatform(conn, "opencode", func() string { return "Box" })
	// Exercise the same capability selection as the stream's ancestor walk.
	reader, ok := any(rp).(platforms.SessionMetadataReader)
	if !ok {
		t.Fatal("remote platform has no narrow metadata read")
	}
	row, err := reader.SessionMetadata(t.Context(), testSessionID)
	if err != nil || row.ParentID != testChildID || row.Platform != string(rp.ID()) || row.RemoteID != rp.remoteID() || fp.summaryCalls != 0 || fp.detailCalls != 0 {
		t.Fatalf("metadata: %+v %v, summary calls %d, detail calls %d", row, err, fp.summaryCalls, fp.detailCalls)
	}
	if _, err := reader.SessionMetadata(t.Context(), "missing"); err == nil {
		t.Fatal("missing session accepted")
	}
}

func TestRemoteMetadataFailsClosedAndSupportsOldOwners(t *testing.T) {
	rp := newRemotePlatform(connectedPair(t, &fakePlatform{id: "opencode"}), "opencode", func() string { return "Box" })
	reader, ok := any(rp).(platforms.SessionMetadataReader)
	if !ok {
		t.Fatal("missing metadata capability")
	}
	if _, err := reader.SessionMetadata(t.Context(), testSessionID); !errors.Is(err, platforms.ErrUnsupported) {
		t.Fatalf("unsupported: %v", err)
	}
	offline := newRemotePlatform(NewRemoteConn("grpc://127.0.0.1:1", "tok"), "opencode", func() string { return "Box" })
	if _, err := platforms.ReadSessionMetadata(t.Context(), offline, testSessionID); !errors.Is(err, platforms.ErrRemoteOffline) {
		t.Fatalf("offline: %v", err)
	}
	// An owner without metadata support can still serve an owner-local summary.
	legacy := &summaryFakePlatform{fakePlatform: &fakePlatform{id: "opencode"}, row: db.Session{ID: testSessionID, ParentID: testChildID}}
	reg := platforms.NewRegistry()
	reg.Register(legacy)
	conn := NewRemoteConn(startRealRemote(t, "tok", "rid", reg), "tok")
	if err := conn.Connect(t.Context()); err != nil {
		t.Fatal(err)
	}
	oldOwner := newRemotePlatform(conn, "opencode", func() string { return "Box" })
	if row, err := platforms.ReadSessionMetadata(t.Context(), oldOwner, testSessionID); err != nil || row.ParentID != testChildID || legacy.detailCalls != 0 {
		t.Fatalf("legacy owner fallback: %+v %v", row, err)
	}
}

type errorMetadataPlatform struct {
	*fakePlatform
	err error
}

func (p *errorMetadataPlatform) SessionMetadata(context.Context, string) (*db.Session, error) {
	return nil, p.err
}

func TestRemoteMetadataPreservesMissingHistoryAndIdentitySentinels(t *testing.T) {
	for _, want := range []error{platforms.ErrNotFound, platforms.ErrHistoryUnavailable, sessioncatalog.ErrCreating} {
		t.Run(want.Error(), func(t *testing.T) {
			fp := &errorMetadataPlatform{fakePlatform: &fakePlatform{id: "antigravity"}, err: want}
			reg := platforms.NewRegistry()
			reg.Register(fp)
			conn := NewRemoteConn(startRealRemote(t, "tok", "rid", reg), "tok")
			if err := conn.Connect(t.Context()); err != nil {
				t.Fatal(err)
			}
			rp := newRemotePlatform(conn, "antigravity", func() string { return "Box" })
			if _, err := platforms.ReadSessionMetadata(t.Context(), rp, testSessionID); !errors.Is(err, want) {
				t.Fatalf("ReadSessionMetadata err = %v, want %v", err, want)
			}
			if conn.Health() != HealthConnected {
				t.Fatalf("owner sentinel poisoned connection health: %v", conn.Health())
			}
		})
	}
}
