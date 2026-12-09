package remote

import (
	"errors"
	"fmt"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
	pb "github.com/ocman/ocman/internal/remote/proto"
	"github.com/ocman/ocman/internal/state"
)

func seedArchive(t *testing.T, store *testInboxStore, n int) {
	t.Helper()
	for i := 1; i <= n; i++ {
		if _, err := store.raw.ExecContext(t.Context(), `INSERT INTO inbox_item (id, title, body, created_at, archived_at) VALUES (?, 'title', 'body', ?, ?)`,
			fmt.Sprintf("item-%d", i), i, i); err != nil {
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

func TestManagerInboxItemPageReadsLocalOwnerInPages(t *testing.T) {
	store := openInboxStore(t)
	seedArchive(t, store, 3)
	mgr := NewManager(platforms.NewRegistry(), hostsvc.NewRouter(localStubHost{}), store.DB, "opencode")
	items, more, err := mgr.InboxItemPage(t.Context(), "local", true, nil, 2)
	if err != nil || !more || pageIDs(items) != "[item-3 item-2]" {
		t.Fatalf("first page = %s, more %t, %v", pageIDs(items), more, err)
	}
	items, more, err = mgr.InboxItemPage(t.Context(), "local", true, &state.InboxCursor{CreatedAt: 2, ID: "item-2"}, 2)
	if err != nil || more || pageIDs(items) != "[item-1]" {
		t.Fatalf("last page = %s, more %t, %v", pageIDs(items), more, err)
	}
	if _, _, err := mgr.InboxItemPage(t.Context(), "missing", true, nil, 2); !errors.Is(err, platforms.ErrRemoteOffline) {
		t.Fatalf("missing owner = %v, want ErrRemoteOffline", err)
	}
}

func TestRemoteInboxItemPage(t *testing.T) {
	store := openInboxStore(t)
	seedArchive(t, store, 3)
	conn := connectInboxRemote(t, "remote-1", store.DB)
	items, more, err := conn.inboxItemPage(t.Context(), true, &state.InboxCursor{CreatedAt: 3, ID: "item-3"}, 1)
	if err != nil || !more || pageIDs(items) != "[item-2]" {
		t.Fatalf("remote page = %s, more %t, %v", pageIDs(items), more, err)
	}

	legacy := &RemoteConn{client: legacyInboxClient{conn.Client()}}
	for _, tc := range []struct {
		before *state.InboxCursor
		want   string
		more   bool
	}{
		{nil, "[item-3 item-2]", true},
		{&state.InboxCursor{CreatedAt: 2, ID: "item-2"}, "[item-1]", false},
	} {
		items, more, err := legacy.inboxItemPage(t.Context(), true, tc.before, 2)
		if err != nil || more != tc.more || pageIDs(items) != tc.want {
			t.Fatalf("legacy page before %+v = %s, more %t, %v", tc.before, pageIDs(items), more, err)
		}
	}
}

func TestRemoteInboxItemPageShrinksOversizedPages(t *testing.T) {
	var limits []int
	conn := &RemoteConn{client: scriptedInboxClient{page: func(req *pb.CallReq) (*pb.JsonResp, error) {
		var page inboxPageRequest
		if err := unmarshalJSON(req.Payload, &page); err != nil {
			t.Fatal(err)
		}
		limits = append(limits, page.Limit)
		if page.Limit > 25 {
			return nil, status.Error(codes.ResourceExhausted, "oversized page")
		}
		return jsonResp(inboxPage{Items: []state.InboxItem{{ID: "a", CreatedAt: 1}}, More: true}, nil)
	}}}
	items, more, err := conn.inboxItemPage(t.Context(), true, nil, 500)
	if err != nil || !more || len(items) != 1 || fmt.Sprint(limits) != "[100 50 25]" {
		t.Fatalf("got %d items, more %t, %v after limits %v", len(items), more, err, limits)
	}
}

func TestRemoteInboxItemPageRejectsBrokenReplies(t *testing.T) {
	for _, tc := range []struct {
		name  string
		reply func() (*pb.JsonResp, error)
		want  codes.Code
	}{
		{"owner error", func() (*pb.JsonResp, error) { return nil, status.Error(codes.Unavailable, "down") }, codes.Unavailable},
		{"empty continuation", func() (*pb.JsonResp, error) { return jsonResp(inboxPage{More: true}, nil) }, codes.Internal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn := &RemoteConn{client: scriptedInboxClient{page: func(*pb.CallReq) (*pb.JsonResp, error) { return tc.reply() }}}
			if items, _, err := conn.inboxItemPage(t.Context(), true, nil, 10); len(items) != 0 || status.Code(err) != tc.want {
				t.Fatalf("got %d items, %v; want %s", len(items), err, tc.want)
			}
		})
	}
}
