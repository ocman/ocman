package remote

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/inbox"
	"github.com/ocman/ocman/internal/module/moduletest"
	"github.com/ocman/ocman/internal/platforms"
	pb "github.com/ocman/ocman/internal/remote/proto"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
)

type testInboxStore struct {
	*state.DB
	raw *sql.DB
}

func openInboxStore(t *testing.T) *testInboxStore {
	t.Helper()
	store := statetest.Open(t)
	return &testInboxStore{DB: store, raw: store.SQL()}
}

func connectInboxRemote(t *testing.T, id string, store *state.DB) *RemoteConn {
	t.Helper()
	srv := NewServer(platforms.NewRegistry(), localStubHost{}, id, "v-test").UseInboxStore(store)
	ln, err := NewListener(ListenConfig{Addr: "127.0.0.1:0", Token: "tok", TrustedOverlay: true}, srv)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = ln.Serve() }()
	t.Cleanup(ln.Stop)

	conn := NewRemoteConn("grpc://"+ln.Addr(), "tok")
	if err := conn.Connect(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(conn.Close)
	return conn
}

func TestRemoteConnInboxRoundTrip(t *testing.T) {
	store := openInboxStore(t)
	first, err := store.CreateSessionInboxItem(t.Context(), "first", "body one", state.InboxGeneral, nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.CreateSessionInboxItem(t.Context(), "second", "body two", state.InboxGeneral, nil)
	if err != nil {
		t.Fatal(err)
	}
	conn := connectInboxRemote(t, "remote-1", store.DB)

	items, err := conn.InboxItems(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	byID := make(map[string]state.InboxItem, len(items))
	for _, item := range items {
		byID[item.ID] = item
	}
	if len(items) != 2 || !reflect.DeepEqual(byID[first.ID], first) || !reflect.DeepEqual(byID[second.ID], second) {
		t.Fatalf("InboxItems = %#v", items)
	}
	if err := conn.MarkInboxItemRead(t.Context(), first.ID); err != nil {
		t.Fatal(err)
	}
	if err := conn.ArchiveInboxItems(t.Context(), []string{second.ID}); err != nil {
		t.Fatal(err)
	}
	items, err = conn.InboxItems(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].ID != first.ID || items[0].ReadAt == 0 {
		t.Fatalf("after read/archive = %#v", items)
	}
	// Older hubs still send allRead.
	if err := hostExec(t.Context(), conn, "ArchiveInboxItems", inboxMutation{AllRead: true}); err != nil {
		t.Fatal(err)
	}
	if items, err = conn.InboxItems(t.Context()); err != nil || len(items) != 0 {
		t.Fatalf("after archive all read = %#v, %v", items, err)
	}
	if items, err = conn.ArchivedInboxItems(t.Context()); err != nil || len(items) != 2 || items[0].ArchivedAt == 0 || items[1].ArchivedAt == 0 {
		t.Fatalf("remote archived = %+v, %v", items, err)
	}
}

func TestRemoteInboxPermissionRoundTrip(t *testing.T) {
	store := openInboxStore(t)
	permission := state.InboxPermission{Platform: "opencode", SessionID: "child-session", PermissionID: "permission", Permission: "bash", Patterns: []string{"git status"}, Metadata: map[string]any{"command": "git status"}}
	if err := store.EnsurePermissionInboxItem(t.Context(), permission); err != nil {
		t.Fatal(err)
	}
	conn := connectInboxRemote(t, "remote-1", store.DB)
	items, err := conn.InboxItems(t.Context())
	if err != nil || len(items) != 1 || items[0].Category != state.InboxPermissionCategory || !reflect.DeepEqual(items[0].Permission, &permission) {
		t.Fatalf("remote permission: %+v, %v", items, err)
	}
	if err := store.ResolvePermissionInboxItem(t.Context(), permission.Platform, permission.SessionID, permission.PermissionID); err != nil {
		t.Fatal(err)
	}
	items, err = conn.InboxItems(t.Context())
	if err != nil || len(items) != 0 {
		t.Fatalf("resolved remote permission: %+v, %v", items, err)
	}
}

func TestRemoteInboxLargeArchive(t *testing.T) {
	store := openInboxStore(t)
	// Identical timestamps also exercise the item ID tie-breaker between pages.
	_, err := store.raw.ExecContext(t.Context(), `WITH RECURSIVE seq(n) AS (
		SELECT 1 UNION ALL SELECT n+1 FROM seq WHERE n < 257
	) INSERT INTO inbox_item (id, title, body, created_at, archived_at)
	SELECT printf('%03d', n), 'Archived result', ?, 1, 2 FROM seq`, strings.Repeat("x", 16<<10))
	if err != nil {
		t.Fatal(err)
	}
	conn := connectInboxRemote(t, "remote-1", store.DB)
	items, err := conn.ArchivedInboxItems(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 257 || items[0].ID != "257" || items[256].ID != "001" || len(items[256].Body) != 16<<10 {
		t.Fatalf("archive returned %d items with missing or out-of-order data", len(items))
	}
	for i := 1; i < len(items); i++ {
		if items[i].ID >= items[i-1].ID || items[i].ArchivedAt != 2 {
			t.Fatalf("archive row %d not in order or not archived: %s", i, items[i].ID)
		}
	}
}

func TestBoundedInboxProbeStopsBeforeReadingTheWholeArchive(t *testing.T) {
	store := openInboxStore(t)
	_, err := store.raw.ExecContext(t.Context(), `WITH RECURSIVE seq(n) AS (
		SELECT 1 UNION ALL SELECT n+1 FROM seq WHERE n < 101
	) INSERT INTO inbox_item (id, title, body, created_at, archived_at, session_json)
	SELECT printf('%03d', n), 'Archived result', ?, 1, 2, CASE WHEN n = 1 THEN '{' ELSE '' END FROM seq`, strings.Repeat("x", 64<<10))
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(platforms.NewRegistry(), localStubHost{}, "remote-1", "v-test").UseInboxStore(store.DB)
	_, err = srv.ArchivedInboxItems(t.Context(), &pb.CallReq{Payload: []byte(boundedInboxProbe)})
	if status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("bounded probe should stop before the malformed oldest row: %v", err)
	}
	if _, err := srv.ArchivedInboxItems(t.Context(), &pb.CallReq{}); err == nil {
		t.Fatal("legacy request did not reach the malformed oldest row")
	}
	_, err = srv.InboxItemPage(t.Context(), &pb.CallReq{Payload: []byte(`{"archived":true,"limit":100}`)})
	if status.Code(err) != codes.Internal || status.Convert(err).Message() != "could not read Inbox storage" {
		t.Fatalf("expected a generic storage error for the malformed row, got %v", err)
	}
}

type delayedInboxClient struct {
	pb.OcmanClient
	pageCalls int
}

func (c *delayedInboxClient) Call(ctx context.Context, req *pb.CallReq, opts ...grpc.CallOption) (*pb.JsonResp, error) {
	if req.Method == "InboxItemPage" {
		c.pageCalls++
	}
	if req.Method == "InboxItemPage" || req.Method == "ArchivedInboxItems" {
		select {
		case <-time.After(140 * time.Millisecond):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return c.OcmanClient.Call(ctx, req, opts...)
}

func TestRemoteInboxHTTPLatency(t *testing.T) {
	for _, tc := range []struct {
		name  string
		body  string
		paged bool
	}{
		{"short messages", "result", false},
		{"oversized list", strings.Repeat("x", 3<<10), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, local := openInboxStore(t), openInboxStore(t)
			_, err := store.raw.ExecContext(t.Context(), `WITH RECURSIVE seq(n) AS (
				SELECT 1 UNION ALL SELECT n+1 FROM seq WHERE n < 1501
			) INSERT INTO inbox_item (id, title, body, created_at, archived_at)
			SELECT printf('%04d', n), 'Archived result', ?, 1, 2 FROM seq`, tc.body)
			if err != nil {
				t.Fatal(err)
			}
			owner := connectInboxRemote(t, "remote-1", store.DB)
			client := &delayedInboxClient{OcmanClient: owner.Client()}
			conn := &RemoteConn{client: client, remoteID: "remote-1"}
			mgr := NewManager(platforms.NewRegistry(), hostsvc.NewRouter(localStubHost{}), local.DB, "opencode")
			t.Cleanup(mgr.Stop)
			mgr.remotes[1] = &managedRemote{localID: 1, conn: conn, host: newRemoteHost(conn)}
			mux := moduletest.Mount(inbox.NewModule(inbox.Deps{Store: local.DB, Remotes: func() inbox.Remotes { return mgr }}))
			r := httptest.NewRecorder()
			mux.ServeHTTP(r, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/inbox?archived=true", nil))
			var response struct{ Items []inbox.ItemView }
			if r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &response) != nil || len(response.Items) != 1501 {
				t.Fatalf("archive status %d, got %d items, want 1501", r.Code, len(response.Items))
			}
			if (client.pageCalls > 0) != tc.paged {
				t.Fatalf("paged calls = %d, want paging: %v", client.pageCalls, tc.paged)
			}
		})
	}
}

type contendedInboxClient struct {
	pb.OcmanClient
	fastOwner bool
	fastReply chan struct{}
	pageStart chan struct{}
	started   *atomic.Int32
}

func (c contendedInboxClient) Call(ctx context.Context, req *pb.CallReq, _ ...grpc.CallOption) (*pb.JsonResp, error) {
	item := state.InboxItem{ID: "archive", ArchivedAt: 2}
	if req.Method == "InboxItemPage" {
		// Fill the paging pool before letting the fitting reply finish. A
		// shared pool or a barrier between phases cannot meet both conditions.
		if c.started.Add(1) == 8 {
			close(c.pageStart)
		}
		select {
		case <-c.fastReply:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return jsonResp(inboxPage{Items: []state.InboxItem{item}}, nil)
	}
	if !c.fastOwner {
		return nil, status.Error(codes.ResourceExhausted, "oversized list")
	}
	select {
	case <-c.pageStart:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	close(c.fastReply)
	return jsonResp([]state.InboxItem{item}, nil)
}

func TestRemoteInboxHTTPProbesAndPagingDoNotBlockEachOther(t *testing.T) {
	store := openInboxStore(t)
	mgr := NewManager(platforms.NewRegistry(), hostsvc.NewRouter(localStubHost{}), nil, "opencode")
	t.Cleanup(mgr.Stop)
	fastReply, pageStart := make(chan struct{}), make(chan struct{})
	var started atomic.Int32
	for i, source := range []string{"big-a", "big-b", "big-c", "big-d", "big-e", "big-f", "big-g", "big-h", "fits"} {
		conn := &RemoteConn{client: contendedInboxClient{fastOwner: source == "fits", fastReply: fastReply, pageStart: pageStart, started: &started}, remoteID: source}
		mgr.remotes[int64(i+1)] = &managedRemote{conn: conn, host: newRemoteHost(conn)}
	}
	mux := moduletest.Mount(inbox.NewModule(inbox.Deps{Store: store.DB, Remotes: func() inbox.Remotes { return mgr }}))
	r := httptest.NewRecorder()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	mux.ServeHTTP(r, httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/inbox?archived=true", nil))
	var response struct{ Items []inbox.ItemView }
	if r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &response) != nil || len(response.Items) != 9 {
		t.Fatalf("archive status %d, got %d owners' messages, want 9", r.Code, len(response.Items))
	}
}

func TestRemoteInboxLargeMessages(t *testing.T) {
	store := openInboxStore(t)
	body := strings.Repeat("x", 2<<20)
	for _, title := range []string{"first", "second"} {
		if _, err := store.CreateSessionInboxItem(t.Context(), title, body, state.InboxGeneral, nil); err != nil {
			t.Fatal(err)
		}
	}
	conn := connectInboxRemote(t, "remote-1", store.DB)
	items, err := conn.InboxItems(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].ID == items[1].ID || items[0].Body != body || items[1].Body != body {
		t.Fatalf("active Inbox returned %d items with missing or truncated data", len(items))
	}
}

type legacyInboxClient struct{ pb.OcmanClient }

func (c legacyInboxClient) Call(ctx context.Context, req *pb.CallReq, opts ...grpc.CallOption) (*pb.JsonResp, error) {
	if req.Method == "InboxItemPage" {
		return nil, status.Error(codes.Unimplemented, "old remote")
	}
	return c.OcmanClient.Call(ctx, req, opts...)
}

func TestRemoteInboxLegacyOwner(t *testing.T) {
	store := openInboxStore(t)
	archived, err := store.CreateSessionInboxItem(t.Context(), "old", "body", state.InboxGeneral, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.ArchiveInboxItems(t.Context(), []string{archived.ID}); err != nil {
		t.Fatal(err)
	}
	conn := &RemoteConn{client: legacyInboxClient{connectInboxRemote(t, "remote-1", store.DB).Client()}}
	items, err := conn.ArchivedInboxItems(t.Context())
	if err != nil || len(items) != 1 || items[0].ID != archived.ID {
		t.Fatalf("legacy archive returned %d items, error %v", len(items), err)
	}
}

type scriptedInboxClient struct {
	pb.OcmanClient
	page func(*pb.CallReq) (*pb.JsonResp, error)
}

func (c scriptedInboxClient) Call(_ context.Context, req *pb.CallReq, _ ...grpc.CallOption) (*pb.JsonResp, error) {
	if req.Method == "InboxItemPage" {
		return c.page(req)
	}
	return nil, status.Error(codes.ResourceExhausted, "oversized legacy list")
}

func TestRemoteInboxDoesNotReturnPartialPages(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  codes.Code
		page inboxPage
		want codes.Code
	}{
		{name: "older owner", err: codes.Unimplemented, want: codes.ResourceExhausted},
		{name: "late error", err: codes.Unavailable, want: codes.Unavailable},
		{name: "empty continuation", page: inboxPage{More: true}, want: codes.Internal},
		{name: "repeated cursor", page: inboxPage{Items: []state.InboxItem{{ID: "a", CreatedAt: 1}}, More: true}, want: codes.Internal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn := &RemoteConn{client: scriptedInboxClient{page: func(req *pb.CallReq) (*pb.JsonResp, error) {
				var page inboxPageRequest
				if err := unmarshalJSON(req.Payload, &page); err != nil {
					t.Fatal(err)
				}
				if tc.err != codes.Unimplemented && page.Before == nil {
					return jsonResp(inboxPage{Items: []state.InboxItem{{ID: "a", CreatedAt: 1}}, More: true}, nil)
				}
				if tc.err != codes.OK {
					return nil, status.Error(tc.err, "page failed")
				}
				return jsonResp(tc.page, nil)
			}}}
			items, err := conn.ArchivedInboxItems(t.Context())
			if len(items) != 0 || status.Code(err) != tc.want {
				t.Fatalf("got %d items, %v; want no items and %s", len(items), err, tc.want)
			}
		})
	}
}

func TestServerInboxRejectsMissingStoreAndMalformedJSON(t *testing.T) {
	server := NewServer(platforms.NewRegistry(), localStubHost{}, "remote-1", "v-test")
	if _, err := server.InboxItems(t.Context(), &pb.CallReq{}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("InboxItems without store = %v", err)
	}
	if _, err := server.ArchivedInboxItems(t.Context(), &pb.CallReq{}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("ArchivedInboxItems without store = %v", err)
	}
	if _, err := server.InboxItemPage(t.Context(), &pb.CallReq{}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("InboxItemPage without store = %v", err)
	}
	if _, err := server.MarkInboxItemRead(t.Context(), &pb.CallReq{}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("MarkInboxItemRead without store = %v", err)
	}
	if _, err := server.MarkInboxItemUnread(t.Context(), &pb.CallReq{}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("MarkInboxItemUnread without store = %v", err)
	}
	if _, err := server.ArchiveInboxItems(t.Context(), &pb.CallReq{}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("ArchiveInboxItems without store = %v", err)
	}

	server.UseInboxStore(openInboxStore(t).DB)
	for _, payload := range []string{"{", `{}`, `{"limit":101}`} {
		if _, err := server.InboxItemPage(t.Context(), &pb.CallReq{Payload: []byte(payload)}); status.Code(err) != codes.InvalidArgument {
			t.Fatalf("InboxItemPage accepted invalid payload %q: %v", payload, err)
		}
	}
	bad := &pb.CallReq{Payload: []byte("{")}
	if _, err := server.MarkInboxItemRead(t.Context(), bad); err == nil {
		t.Fatal("MarkInboxItemRead accepted malformed JSON")
	}
	if _, err := server.MarkInboxItemUnread(t.Context(), bad); err == nil {
		t.Fatal("MarkInboxItemUnread accepted malformed JSON")
	}
	if _, err := server.ArchiveInboxItems(t.Context(), bad); err == nil {
		t.Fatal("ArchiveInboxItems accepted malformed JSON")
	}
}

func TestManagerInboxKeepsOwnerLocalIDsIsolated(t *testing.T) {
	localStore := openInboxStore(t)
	remoteStore := openInboxStore(t)
	localItem, err := localStore.CreateSessionInboxItem(t.Context(), "local", "local body", state.InboxGeneral, nil)
	if err != nil {
		t.Fatal(err)
	}
	remoteItem, err := remoteStore.CreateSessionInboxItem(t.Context(), "remote", "remote body", state.InboxGeneral, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := remoteStore.raw.ExecContext(t.Context(), `UPDATE inbox_item SET id = ? WHERE id = ?`, localItem.ID, remoteItem.ID); err != nil {
		t.Fatal(err)
	}
	remoteItem.ID = localItem.ID

	conn := connectInboxRemote(t, "remote-1", remoteStore.DB)
	mgr := NewManager(platforms.NewRegistry(), hostsvc.NewRouter(localStubHost{}), localStore.DB, "opencode")
	t.Cleanup(mgr.Stop)
	mr := &managedRemote{localID: 1, conn: conn}
	mgr.remotes[1] = mr
	if !mgr.publishAdapters(1, mr, []*remotePlatform{newRemotePlatform(conn, "opencode", func() string { return "remote" })}, newRemoteHost(conn)) {
		t.Fatal("publishing remote")
	}

	// IDs are opaque but owner-local; the explicit source selects the store.
	if err := mgr.MarkInboxItemRead(t.Context(), "remote-1", remoteItem.ID); err != nil {
		t.Fatal(err)
	}
	localItems, _ := mgr.InboxItems(t.Context(), "local")
	remoteItems, _ := mgr.InboxItems(t.Context(), "remote-1")
	if len(localItems) != 1 || localItems[0].ReadAt != 0 {
		t.Fatalf("local items = %#v", localItems)
	}
	if len(remoteItems) != 1 || remoteItems[0].ReadAt == 0 {
		t.Fatalf("remote items = %#v", remoteItems)
	}
	if err := mgr.MarkInboxItemRead(t.Context(), "local", localItem.ID); err != nil {
		t.Fatal(err)
	}
	if err := mgr.MarkInboxItemUnread(t.Context(), "remote-1", remoteItem.ID); err != nil {
		t.Fatal(err)
	}
	localItems, _ = mgr.InboxItems(t.Context(), "local")
	remoteItems, _ = mgr.InboxItems(t.Context(), "remote-1")
	if localItems[0].ReadAt == 0 || remoteItems[0].ReadAt != 0 {
		t.Fatalf("unread mutation crossed owners: local=%+v remote=%+v", localItems, remoteItems)
	}
	if err := mgr.MarkInboxItemUnread(t.Context(), "local", localItem.ID); err != nil {
		t.Fatal(err)
	}
	localItems, _ = mgr.InboxItems(t.Context(), "local")
	if localItems[0].ReadAt != 0 {
		t.Fatalf("local unread mutation failed: %+v", localItems)
	}
	if err := mgr.ArchiveInboxItems(t.Context(), "local", []string{localItem.ID}); err != nil {
		t.Fatal(err)
	}
	if localItems, _ = mgr.InboxItems(t.Context(), "local"); len(localItems) != 0 {
		t.Fatalf("local items after archive = %#v", localItems)
	}
	if archived, err := mgr.ArchivedInboxItems(t.Context(), "local"); err != nil || len(archived) != 1 || archived[0].ID != localItem.ID {
		t.Fatalf("local archive = %+v, %v", archived, err)
	}
	if remoteItems, _ = mgr.InboxItems(t.Context(), "remote-1"); len(remoteItems) != 1 {
		t.Fatalf("remote item archived through local owner: %#v", remoteItems)
	}
	if err := mgr.ArchiveInboxItems(t.Context(), "remote-1", []string{remoteItem.ID}); err != nil {
		t.Fatal(err)
	}
	if remoteItems, _ = mgr.InboxItems(t.Context(), "remote-1"); len(remoteItems) != 0 {
		t.Fatalf("remote items after archive = %#v", remoteItems)
	}
	if archived, err := mgr.ArchivedInboxItems(t.Context(), "remote-1"); err != nil || len(archived) != 1 || archived[0].ID != remoteItem.ID {
		t.Fatalf("remote archive = %+v, %v", archived, err)
	}
}

func TestManagerInboxOwnerSelectionFailsClosed(t *testing.T) {
	store := openInboxStore(t)
	item, err := store.CreateSessionInboxItem(t.Context(), "keep unread", "body", state.InboxGeneral, nil)
	if err != nil {
		t.Fatal(err)
	}
	mgr := NewManager(platforms.NewRegistry(), hostsvc.NewRouter(localStubHost{}), store.DB, "opencode")

	for _, source := range []string{"", "missing"} {
		if err := mgr.MarkInboxItemUnread(t.Context(), source, item.ID); !errors.Is(err, platforms.ErrRemoteOffline) {
			t.Errorf("MarkInboxItemUnread source %q = %v, want ErrRemoteOffline", source, err)
		}
		if err := mgr.MarkInboxItemRead(t.Context(), source, item.ID); !errors.Is(err, platforms.ErrRemoteOffline) {
			t.Errorf("MarkInboxItemRead source %q = %v, want ErrRemoteOffline", source, err)
		}
	}
	items, err := store.ListInboxItems(t.Context())
	if err != nil || len(items) != 1 || items[0].ReadAt != 0 {
		t.Fatalf("local Inbox changed after unknown owner: %#v, %v", items, err)
	}

	conn := &RemoteConn{remoteID: "offline", health: HealthOffline}
	mr := &managedRemote{localID: 1, conn: conn, host: newRemoteHost(conn)}
	mgr.remotes[1] = mr
	if _, err := mgr.InboxItems(t.Context(), "offline"); !errors.Is(err, platforms.ErrRemoteOffline) {
		t.Fatalf("InboxItems offline = %v, want ErrRemoteOffline", err)
	}
	if err := mgr.MarkInboxItemRead(t.Context(), "offline", item.ID); !errors.Is(err, platforms.ErrRemoteOffline) {
		t.Fatalf("MarkInboxItemRead offline = %v, want ErrRemoteOffline", err)
	}
	if err := mgr.MarkInboxItemUnread(t.Context(), "offline", item.ID); !errors.Is(err, platforms.ErrRemoteOffline) {
		t.Fatalf("MarkInboxItemUnread offline = %v, want ErrRemoteOffline", err)
	}
	for _, source := range []string{"missing", "offline"} {
		if _, err := mgr.ArchivedInboxItems(t.Context(), source); !errors.Is(err, platforms.ErrRemoteOffline) {
			t.Errorf("ArchivedInboxItems source %q = %v", source, err)
		}
		if err := mgr.ArchiveInboxItems(t.Context(), source, []string{item.ID}); !errors.Is(err, platforms.ErrRemoteOffline) {
			t.Errorf("ArchiveInboxItems source %q = %v, want ErrRemoteOffline", source, err)
		}
	}
}
