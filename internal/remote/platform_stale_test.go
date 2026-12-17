package remote

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/ocman/ocman/internal/db"
	pb "github.com/ocman/ocman/internal/remote/proto"
)

// filteringSessionsClient answers Sessions like a remote ocman would
// (filtered by dir/since on the owner) and fails on demand.
type filteringSessionsClient struct {
	pb.OcmanClient

	mu       sync.Mutex
	sessions []db.Session
	fail     bool
}

func (c *filteringSessionsClient) Sessions(_ context.Context, in *pb.SessionsReq, _ ...grpc.CallOption) (*pb.JsonResp, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.fail {
		return nil, errors.New("transport broken")
	}
	var out []db.Session
	for _, s := range c.sessions {
		if (in.Dir == "" || s.Directory == in.Dir) && (in.Since == 0 || s.TimeUpdated >= in.Since) {
			out = append(out, s)
		}
	}
	b, err := marshalJSON(out)
	return &pb.JsonResp{Payload: b}, err
}

func sessionIDs(sessions []db.Session) []string {
	ids := make([]string, 0, len(sessions))
	for _, s := range sessions {
		ids = append(ids, s.ID)
	}
	slices.Sort(ids)
	return ids
}

// TestRemotePlatform_StaleFallbackHonoursFilters guards the offline
// fallback: a failed request must get last-known rows matching *its own*
// dir/since, a filtered success must not replace the broad snapshot, and
// ownership must never shrink because of a filtered listing.
func TestRemotePlatform_StaleFallbackHonoursFilters(t *testing.T) {
	ctx := context.Background()
	client := &filteringSessionsClient{sessions: []db.Session{
		{ID: staleAOld, Directory: "/a", TimeUpdated: 100},
		{ID: staleANew, Directory: "/a", TimeUpdated: 300},
		{ID: staleBOld, Directory: "/b", TimeUpdated: 100},
		{ID: staleBNew, Directory: "/b", TimeUpdated: 300},
	}}
	conn := &RemoteConn{client: client, health: HealthConnected, remoteID: "rid"}
	rp := newRemotePlatform(conn, "opencode", func() string { return "Box" })

	list := func(dir string, since int64) []db.Session {
		t.Helper()
		got, err := rp.Sessions(ctx, dir, since)
		if err != nil {
			t.Fatalf("Sessions(%q, %d): %v", dir, since, err)
		}
		return got
	}
	expect := func(name string, got []db.Session, stale bool, want ...string) {
		t.Helper()
		if ids := sessionIDs(got); !slices.Equal(ids, want) {
			t.Fatalf("%s: ids = %v, want %v", name, ids, want)
		}
		for _, s := range got {
			if s.Stale != stale || s.RemoteID != "rid" || s.RemoteName != "Box" || s.Platform != "r-rid:opencode" {
				t.Fatalf("%s: bad stamping %+v (want stale=%v)", name, s, stale)
			}
		}
	}

	expect("broad", list("", 0), false, staleANew, staleAOld, staleBNew, staleBOld)

	// A session created after the broad listing shows up in a filtered one.
	client.mu.Lock()
	client.sessions = append(client.sessions, db.Session{ID: staleANewer, Directory: "/a", TimeUpdated: 400})
	client.mu.Unlock()
	expect("filtered A", list("/a", 200), false, staleANew, staleANewer)

	// The remote fails while the adapter is still admitted.
	client.mu.Lock()
	client.fail = true
	client.mu.Unlock()

	expect("stale B since", list("/b", 200), true, staleBNew)
	expect("stale B", list("/b", 0), true, staleBNew, staleBOld)
	expect("stale since", list("", 200), true, staleANew, staleBNew)
	expect("stale broad", list("", 0), true, staleANew, staleAOld, staleBNew, staleBOld)

	for _, id := range []string{staleAOld, staleANew, staleANewer, staleBOld, staleBNew} {
		if !rp.Owns(ctx, id) {
			t.Errorf("Owns(%q) = false after filtered listing, want true", id)
		}
	}

	// No client at all (disconnected) takes the same filtered path.
	conn.mu.Lock()
	conn.client = nil
	conn.mu.Unlock()
	expect("nil client A", list("/a", 0), true, staleANew, staleAOld)

	// A broad success is authoritative: ownership shrinks to what it lists.
	conn.mu.Lock()
	conn.client = client
	conn.mu.Unlock()
	client.mu.Lock()
	client.fail = false
	client.sessions = client.sessions[:1]
	client.mu.Unlock()
	expect("broad after delete", list("", 0), false, staleAOld)
	if rp.Owns(ctx, staleBNew) {
		t.Error("Owns(b-new) = true after a broad listing dropped it")
	}
}

type errSessionsClient struct {
	pb.OcmanClient
	err error
}

func (c *errSessionsClient) Sessions(_ context.Context, _ *pb.SessionsReq, _ ...grpc.CallOption) (*pb.JsonResp, error) {
	return nil, c.err
}

func (c *errSessionsClient) Session(_ context.Context, _ *pb.SessionReq, _ ...grpc.CallOption) (*pb.JsonResp, error) {
	return nil, c.err
}

func TestRemotePlatform_SessionCallerCancelDoesNotMarkOffline(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	conn := &RemoteConn{
		client:   &errSessionsClient{err: status.Error(codes.Canceled, "context canceled")},
		health:   HealthConnected,
		remoteID: "rid",
	}
	rp := newRemotePlatform(conn, "opencode", func() string { return "Box" })
	if _, err := rp.Session(ctx, "s1", 10, 0); err == nil {
		t.Fatal("expected error from canceled Session call")
	}
	if got := conn.Health(); got != HealthConnected {
		t.Fatalf("conn.Health() = %q, want %q", got, HealthConnected)
	}
}

func TestRemotePlatform_SessionsCallerContextDoesNotMarkOffline(t *testing.T) {
	cases := []struct {
		name      string
		makeCtx   func() (context.Context, context.CancelFunc)
		rpcErr    error
		wantState Health
	}{
		{
			name: "caller canceled",
			makeCtx: func() (context.Context, context.CancelFunc) {
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				return ctx, cancel
			},
			rpcErr:    status.Error(codes.Canceled, "context canceled"),
			wantState: HealthConnected,
		},
		{
			name: "caller deadline exceeded",
			makeCtx: func() (context.Context, context.CancelFunc) {
				ctx, cancel := context.WithDeadline(context.Background(), time.Unix(0, 0))
				return ctx, cancel
			},
			rpcErr:    status.Error(codes.DeadlineExceeded, "context deadline exceeded"),
			wantState: HealthConnected,
		},
		{
			name: "transport unavailable still marks offline",
			makeCtx: func() (context.Context, context.CancelFunc) {
				return context.Background(), func() {}
			},
			rpcErr:    status.Error(codes.Unavailable, "connection refused"),
			wantState: HealthOffline,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := tc.makeCtx()
			defer cancel()
			conn := &RemoteConn{
				client:   &errSessionsClient{err: tc.rpcErr},
				health:   HealthConnected,
				remoteID: "rid",
			}
			rp := newRemotePlatform(conn, "opencode", func() string { return "Box" })
			_, _ = rp.Sessions(ctx, "", 0)
			if got := conn.Health(); got != tc.wantState {
				t.Fatalf("conn.Health() = %q, want %q", got, tc.wantState)
			}
		})
	}
}

// Ordered like the native names they replace: a-new < a-newer < a-old < b-new < b-old.
const (
	staleANew   = "ocm_00000000-0000-4000-8000-0000000000a1"
	staleANewer = "ocm_00000000-0000-4000-8000-0000000000a2"
	staleAOld   = "ocm_00000000-0000-4000-8000-0000000000a3"
	staleBNew   = "ocm_00000000-0000-4000-8000-0000000000b1"
	staleBOld   = "ocm_00000000-0000-4000-8000-0000000000b2"
)
