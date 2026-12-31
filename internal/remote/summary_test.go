package remote

import (
	"context"
	"errors"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	pb "github.com/ocman/ocman/internal/remote/proto"
)

type summaryFakePlatform struct {
	*fakePlatform
	row         db.Session
	detailCalls int
}

func (f *summaryFakePlatform) SessionSummary(_ context.Context, id string) (*db.Session, error) {
	if id != f.row.ID {
		return nil, platforms.ErrNotFound
	}
	return &f.row, nil
}

type storedSummaryFakePlatform struct{ *summaryFakePlatform }

func (f storedSummaryFakePlatform) StoredSessionSummary(ctx context.Context, id string) (*db.Session, error) {
	legacy, err := f.SessionSummary(ctx, id)
	if err != nil {
		return nil, err
	}
	stored := *legacy
	stored.TotalEstCost = 8
	return &stored, nil
}

func (f *summaryFakePlatform) Session(context.Context, string, int, int) (*platforms.SessionDetail, error) {
	f.detailCalls++
	return nil, errors.New("detail must not be read")
}

func TestRemoteSessionSummary(t *testing.T) {
	fp := &summaryFakePlatform{fakePlatform: &fakePlatform{id: "opencode"}, row: db.Session{ID: testSessionID, Title: "Old pinned", Status: db.StatusInterrupted, TotalEstCost: 2}}
	reg := platforms.NewRegistry()
	reg.Register(storedSummaryFakePlatform{fp})
	conn := NewRemoteConn(startRealRemote(t, "tok", "rid", reg), "tok")
	if err := conn.Connect(t.Context()); err != nil {
		t.Fatal(err)
	}
	rp := newRemotePlatform(conn, "opencode", func() string { return "Box" })
	row, err := platforms.ReadSessionSummary(t.Context(), rp, testSessionID)
	if err != nil {
		t.Fatal(err)
	}
	if row.Title != fp.row.Title || row.Status != fp.row.Status || row.Platform != string(rp.ID()) || row.RemoteID != rp.remoteID() || row.RemoteName != "Box" || fp.detailCalls != 0 {
		t.Fatalf("summary = %+v; detail calls=%d", row, fp.detailCalls)
	}
	stored, err := rp.StoredSessionSummary(t.Context(), testSessionID)
	if err != nil || stored.TotalEstCost != 8 || stored.Platform != string(rp.ID()) || fp.detailCalls != 0 {
		t.Fatalf("stored summary = %+v, %v; detail calls=%d", stored, err, fp.detailCalls)
	}
	if _, err := rp.SessionSummary(t.Context(), "deleted"); err == nil {
		t.Fatal("missing session returned a row")
	}
}

func TestRemoteStoredSessionSummaryFallsBackForOlderOwner(t *testing.T) {
	owner := &summaryFakePlatform{
		fakePlatform: &fakePlatform{id: "opencode"},
		row:          db.Session{ID: testSessionID, TotalCost: 2, TotalEstCost: 3, TotalEffectiveCost: 4},
	}
	reg := platforms.NewRegistry()
	reg.Register(owner)
	conn := NewRemoteConn(startRealRemote(t, "tok", "rid", reg), "tok")
	if err := conn.Connect(t.Context()); err != nil {
		t.Fatal(err)
	}
	rp := newRemotePlatform(conn, "opencode", func() string { return "Box" })
	row, err := rp.StoredSessionSummary(t.Context(), testSessionID)
	if err != nil {
		t.Fatal(err)
	}
	if row.Platform != string(rp.ID()) || row.TotalCost != 2 || row.TotalEstCost != 3 || row.TotalEffectiveCost != 4 || owner.detailCalls != 0 {
		t.Fatalf("older owner’s stored summary = %+v, detail calls = %d", row, owner.detailCalls)
	}
}

func TestRemoteSessionSummaryUnsupportedAndOffline(t *testing.T) {
	rp := newRemotePlatform(connectedPair(t, &fakePlatform{id: "opencode"}), "opencode", func() string { return "Box" })
	if _, err := rp.SessionSummary(t.Context(), testSessionID); !errors.Is(err, platforms.ErrUnsupported) {
		t.Fatalf("unsupported: %v", err)
	}
	offline := newRemotePlatform(NewRemoteConn("grpc://127.0.0.1:1", "tok"), "opencode", func() string { return "Box" })
	if _, err := offline.SessionSummary(t.Context(), testSessionID); !errors.Is(err, platforms.ErrRemoteOffline) {
		t.Fatalf("offline: %v", err)
	}
	srv := NewServer(platforms.NewRegistry(), nil, "rid", "test")
	if _, err := srv.SessionSummary(t.Context(), &pb.CallReq{Platform: "absent"}); err == nil {
		t.Fatal("unknown platform accepted")
	}
}
