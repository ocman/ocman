package remote

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
	pb "github.com/ocman/ocman/internal/remote/proto"
	"github.com/ocman/ocman/internal/state"
)

// seedArchive archives item-1 last, so archive order differs from creation order.
func seedArchive(t *testing.T, store *testInboxStore, n int) {
	t.Helper()
	for i := 1; i <= n; i++ {
		if _, err := store.raw.ExecContext(t.Context(), `INSERT INTO inbox_item (id, title, body, created_at, archived_at) VALUES (?, 'title', 'body', ?, ?)`,
			fmt.Sprintf("item-%d", i), i, 10-i); err != nil {
			t.Fatal(err)
		}
	}
}

func pageIDs(items []state.InboxItem) string {
	ids := make([]string, len(items))
	for i, item := range items {
		ids[i] = item.ID
	}
	return fmt.Sprint(ids)
}

// archiveClient answers chosen methods itself and forwards the rest.
type archiveClient struct {
	pb.OcmanClient
	answer map[string]func(*pb.CallReq) (*pb.JsonResp, error)
}

func (c archiveClient) Call(ctx context.Context, req *pb.CallReq, opts ...grpc.CallOption) (*pb.JsonResp, error) {
	if answer, ok := c.answer[req.Method]; ok {
		return answer(req)
	}
	return c.OcmanClient.Call(ctx, req, opts...)
}

func failWith(code codes.Code) func(*pb.CallReq) (*pb.JsonResp, error) {
	return func(*pb.CallReq) (*pb.JsonResp, error) { return nil, status.Error(code, "owner failed") }
}

func TestManagerArchivedInboxPageReadsLocalOwnerByArchiveTime(t *testing.T) {
	store := openInboxStore(t)
	seedArchive(t, store, 3)
	mgr := NewManager(platforms.NewRegistry(), hostsvc.NewRouter(localStubHost{}), store.DB, "opencode")
	items, more, err := mgr.ArchivedInboxPage(t.Context(), "local", nil, 2)
	if err != nil || !more || pageIDs(items) != "[item-1 item-2]" {
		t.Fatalf("first page = %s, more %t, %v", pageIDs(items), more, err)
	}
	items, more, err = mgr.ArchivedInboxPage(t.Context(), "local", &state.ArchiveCursor{ArchivedAt: 8, ID: "item-2"}, 2)
	if err != nil || more || pageIDs(items) != "[item-3]" {
		t.Fatalf("last page = %s, more %t, %v", pageIDs(items), more, err)
	}
	if _, _, err := mgr.ArchivedInboxPage(t.Context(), "missing", nil, 2); !errors.Is(err, platforms.ErrRemoteOffline) {
		t.Fatalf("missing owner = %v, want ErrRemoteOffline", err)
	}
}

func TestRemoteArchivedInboxPage(t *testing.T) {
	store := openInboxStore(t)
	seedArchive(t, store, 3)
	conn := connectInboxRemote(t, "remote-1", store.DB)
	items, more, err := conn.archivedInboxPage(t.Context(), &state.ArchiveCursor{ArchivedAt: 9, ID: "item-1"}, 1)
	if err != nil || !more || pageIDs(items) != "[item-2]" {
		t.Fatalf("remote page = %s, more %t, %v", pageIDs(items), more, err)
	}

	legacy := &RemoteConn{client: archiveClient{conn.Client(), map[string]func(*pb.CallReq) (*pb.JsonResp, error){"ArchivedInboxPage": failWith(codes.Unimplemented)}}}
	for _, tc := range []struct {
		before *state.ArchiveCursor
		want   string
		more   bool
	}{
		{nil, "[item-1 item-2]", true},
		{&state.ArchiveCursor{ArchivedAt: 8, ID: "item-2"}, "[item-3]", false},
	} {
		items, more, err := legacy.archivedInboxPage(t.Context(), tc.before, 2)
		if err != nil || more != tc.more || pageIDs(items) != tc.want {
			t.Fatalf("legacy page before %+v = %s, more %t, %v", tc.before, pageIDs(items), more, err)
		}
	}

	// An owner that can still page by creation time must not be walked in full
	// on every archive batch.
	walked := false
	tooLarge := &RemoteConn{client: archiveClient{conn.Client(), map[string]func(*pb.CallReq) (*pb.JsonResp, error){
		"ArchivedInboxPage":  failWith(codes.Unimplemented),
		"ArchivedInboxItems": failWith(codes.ResourceExhausted),
		"InboxItemPage": func(req *pb.CallReq) (*pb.JsonResp, error) {
			walked = true
			return conn.Client().Call(t.Context(), req)
		},
	}}}
	if _, _, err := tooLarge.archivedInboxPage(t.Context(), nil, 2); !errors.Is(err, state.ErrInboxArchiveTooLarge) || walked {
		t.Fatalf("oversized legacy archive = %v, walked pages %t; want ErrInboxArchiveTooLarge without a walk", err, walked)
	}
	broken := &RemoteConn{client: archiveClient{conn.Client(), map[string]func(*pb.CallReq) (*pb.JsonResp, error){
		"ArchivedInboxPage": failWith(codes.Unimplemented), "ArchivedInboxItems": failWith(codes.Unavailable),
	}}}
	if _, _, err := broken.archivedInboxPage(t.Context(), nil, 2); status.Code(err) != codes.Unavailable || errors.Is(err, state.ErrInboxArchiveTooLarge) {
		t.Fatalf("unavailable legacy owner = %v", err)
	}
}

func TestRemoteArchivedInboxPageShrinksOversizedPages(t *testing.T) {
	var limits []int
	conn := &RemoteConn{client: archiveClient{answer: map[string]func(*pb.CallReq) (*pb.JsonResp, error){"ArchivedInboxPage": func(req *pb.CallReq) (*pb.JsonResp, error) {
		var page archivePageRequest
		if err := unmarshalJSON(req.Payload, &page); err != nil {
			t.Fatal(err)
		}
		limits = append(limits, page.Limit)
		if page.Limit > 25 {
			return nil, status.Error(codes.ResourceExhausted, "oversized page")
		}
		return jsonResp(inboxPage{Items: []state.InboxItem{{ID: "a", ArchivedAt: 1}}, More: true}, nil)
	}}}}
	items, more, err := conn.archivedInboxPage(t.Context(), nil, 500)
	if err != nil || !more || len(items) != 1 || fmt.Sprint(limits) != "[100 50 25]" {
		t.Fatalf("got %d items, more %t, %v after limits %v", len(items), more, err, limits)
	}
}

func TestRemoteArchivedInboxPageRejectsBrokenReplies(t *testing.T) {
	for _, tc := range []struct {
		name  string
		reply func(*pb.CallReq) (*pb.JsonResp, error)
		want  codes.Code
	}{
		{"owner error", failWith(codes.Unavailable), codes.Unavailable},
		{"empty continuation", func(*pb.CallReq) (*pb.JsonResp, error) { return jsonResp(inboxPage{More: true}, nil) }, codes.Internal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn := &RemoteConn{client: archiveClient{answer: map[string]func(*pb.CallReq) (*pb.JsonResp, error){"ArchivedInboxPage": tc.reply}}}
			if items, _, err := conn.archivedInboxPage(t.Context(), nil, 10); len(items) != 0 || status.Code(err) != tc.want {
				t.Fatalf("got %d items, %v; want %s", len(items), err, tc.want)
			}
		})
	}
}

func TestArchivedInboxPageRPCRejectsInvalidRequests(t *testing.T) {
	server := NewServer(platforms.NewRegistry(), localStubHost{}, "remote-1", "v-test")
	if _, err := server.ArchivedInboxPage(t.Context(), &pb.CallReq{}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("without store = %v", err)
	}
	server.UseInboxStore(openInboxStore(t).DB)
	for _, payload := range []string{"{", `{}`, `{"limit":101}`} {
		if _, err := server.ArchivedInboxPage(t.Context(), &pb.CallReq{Payload: []byte(payload)}); status.Code(err) != codes.InvalidArgument {
			t.Fatalf("payload %q = %v", payload, err)
		}
	}
}

func TestManagerInboxItemReadsOneItemFromItsOwner(t *testing.T) {
	localStore, remoteStore := openInboxStore(t), openInboxStore(t)
	seedArchive(t, localStore, 1)
	seedArchive(t, remoteStore, 2)
	conn := connectInboxRemote(t, "remote-1", remoteStore.DB)
	mgr := NewManager(platforms.NewRegistry(), hostsvc.NewRouter(localStubHost{}), localStore.DB, "opencode")
	t.Cleanup(mgr.Stop)
	mr := &managedRemote{localID: 1, conn: conn}
	mgr.remotes[1] = mr
	if !mgr.publishAdapters(1, mr, []*remotePlatform{newRemotePlatform(conn, "opencode", func() string { return "remote" })}, newRemoteHost(conn)) {
		t.Fatal("publishing remote")
	}
	for _, tc := range []struct {
		source, id string
		found      bool
	}{
		{"local", "item-1", true},
		{"local", "item-2", false},
		{"remote-1", "item-2", true},
		{"remote-1", "missing", false},
	} {
		item, found, err := mgr.InboxItem(t.Context(), tc.source, tc.id)
		if err != nil || found != tc.found || found && (item.ID != tc.id || item.ArchivedAt == 0) {
			t.Errorf("%s/%s = %+v, %t, %v", tc.source, tc.id, item, found, err)
		}
	}
	if _, _, err := mgr.InboxItem(t.Context(), "gone", "item-1"); !errors.Is(err, platforms.ErrRemoteOffline) {
		t.Fatalf("missing owner = %v", err)
	}
}

func TestInboxItemRPCEdgeCases(t *testing.T) {
	server := NewServer(platforms.NewRegistry(), localStubHost{}, "remote-1", "v-test")
	if _, err := server.InboxItem(t.Context(), &pb.CallReq{}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("without store = %v", err)
	}
	server.UseInboxStore(openInboxStore(t).DB)
	for _, payload := range []string{"{", `{}`} {
		if _, err := server.InboxItem(t.Context(), &pb.CallReq{Payload: []byte(payload)}); status.Code(err) != codes.InvalidArgument {
			t.Fatalf("payload %q = %v", payload, err)
		}
	}
	for _, tc := range []struct {
		code codes.Code
		want error
	}{{codes.Unimplemented, state.ErrInboxItemLookupUnsupported}, {codes.NotFound, nil}, {codes.Unavailable, nil}} {
		conn := &RemoteConn{client: archiveClient{answer: map[string]func(*pb.CallReq) (*pb.JsonResp, error){"InboxItem": failWith(tc.code)}}}
		_, found, err := conn.inboxItem(t.Context(), "x")
		if found || tc.want != nil && !errors.Is(err, tc.want) || tc.code == codes.NotFound && err != nil || tc.code == codes.Unavailable && status.Code(err) != codes.Unavailable {
			t.Errorf("%s: found %t, err %v", tc.code, found, err)
		}
	}
}
