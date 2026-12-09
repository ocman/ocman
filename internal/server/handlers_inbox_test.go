package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/inbox"
	"github.com/ocman/ocman/internal/module/moduletest"
	"github.com/ocman/ocman/internal/srvtiming"
	"github.com/ocman/ocman/internal/state"
)

func TestInboxHTTPValidatorTracksRemoteAndReadChanges(t *testing.T) {
	srv := testServer(t)
	remote := state.InboxItem{ID: "remote-item", Title: "remote", Body: strings.Repeat("body ", 40), CreatedAt: 1}
	online := true
	useInboxRemotes(srv, []string{"local", "machine"}, func(_ context.Context, source string) ([]state.InboxItem, error) {
		if source == "local" {
			return nil, nil
		}
		if !online {
			return nil, errors.New("test remote unavailable")
		}
		return []state.InboxItem{remote}, nil
	})
	mux := mustRoutes(t, srv)
	get := func(tag string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/api/inbox", nil)
		if tag != "" {
			r.Header.Set("If-None-Match", tag)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	first := get("")
	tag := first.Header().Get("ETag")
	if first.Code != 200 || tag == "" {
		t.Fatalf("initial response = %d, tag %q", first.Code, tag)
	}
	if w := get(tag); w.Code != 304 || w.Body.Len() != 0 {
		t.Fatalf("unchanged response = %d %q", w.Code, w.Body)
	}
	remote.ReadAt = 2
	read := get(tag)
	if read.Code != 200 || !bytes.Contains(read.Body.Bytes(), []byte(`"readAt":2`)) {
		t.Fatalf("read response = %d %q", read.Code, read.Body)
	}
	online = false
	if w := get(read.Header().Get("ETag")); w.Code != 200 || bytes.Contains(w.Body.Bytes(), []byte("remote-item")) {
		t.Fatalf("remote failure response = %d %q", w.Code, w.Body)
	}
}

func TestInboxHTTPKeepsSuccessfulSourcesWhenRemoteListFails(t *testing.T) {
	srv := testServer(t)
	useInboxRemotes(srv, []string{"local", "remote-1"}, func(_ context.Context, source string) ([]state.InboxItem, error) {
		if source == "remote-1" {
			return nil, errors.New("remote unavailable")
		}
		return []state.InboxItem{{ID: "local-item", Title: "local", Body: "body", CreatedAt: 1}}, nil
	})
	mux := mustRoutes(t, srv)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/inbox", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("partial list status = %d, want 200", rec.Code)
	}
	var response struct {
		Items []inbox.ItemView `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if len(response.Items) != 1 || response.Items[0].RemoteID != "local" {
		t.Fatalf("partial list response = %+v", response)
	}
}

func TestInboxHTTPArchivedListFitsProxyHeaderLimit(t *testing.T) {
	srv := testServer(t)
	const archivedCount = 400
	ids := make([]string, 0, archivedCount)
	for i := range archivedCount {
		item, err := srv.stateDB.CreateSessionInboxItem(t.Context(), "Completed", "body", state.InboxGeneral,
			&state.InboxSession{Platform: "opencode", SessionID: fmt.Sprintf("session-%d", i)})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, item.ID)
	}
	if err := srv.stateDB.ArchiveInboxItems(t.Context(), ids); err != nil {
		t.Fatal(err)
	}
	srv.inboxMod.set(inbox.NewModule(inbox.Deps{Store: srv.stateDB, SessionTitle: func(ctx context.Context, _ string) string {
		srvtiming.Record(ctx, "resolve_miss", time.Millisecond, "no adapter claimed session")
		return ""
	}}))
	server := httptest.NewServer(withRequestTiming(mustRoutes(t, srv)))
	defer server.Close()
	transport := &http.Transport{MaxResponseHeaderBytes: 16 << 10}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 5 * time.Second}
	res, err := client.Get(server.URL + "/api/inbox?archived=true")
	if err != nil {
		t.Fatalf("proxy could not read archived Inbox response: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || res.Header.Get("Server-Timing") == "" {
		t.Fatalf("archived list status = %d, timing header present = %t", res.StatusCode, res.Header.Get("Server-Timing") != "")
	}
	var response struct{ Items []inbox.ItemView }
	if err := json.NewDecoder(res.Body).Decode(&response); err != nil {
		t.Fatal(err)
	}
	if len(response.Items) != archivedCount {
		t.Fatalf("got %d archived items, want %d", len(response.Items), archivedCount)
	}
}

func TestInboxHTTPProjectsPermissionOwner(t *testing.T) {
	srv := testServer(t)
	permission := &state.InboxPermission{Platform: "opencode", SessionID: "child", PermissionID: "request"}
	useInboxRemotes(srv, []string{"local", "remote-1"}, func(_ context.Context, source string) ([]state.InboxItem, error) {
		if source == "local" {
			return []state.InboxItem{{ID: "legacy", Title: "Old message"}}, nil
		}
		return []state.InboxItem{{ID: "request", Title: "Permission", Category: state.InboxPermissionCategory, Permission: permission}}, nil
	})
	mux := mustRoutes(t, srv)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/inbox", nil))
	var response struct {
		Items []inbox.ItemView `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if len(response.Items) != 2 {
		t.Fatalf("response: %s", rec.Body.String())
	}
	for _, item := range response.Items {
		if item.RemoteID == "local" && item.Category != state.InboxGeneral {
			t.Fatalf("legacy category: %+v", item)
		}
		if item.RemoteID == "remote-1" && (item.Permission == nil || item.Permission.Platform != "r-remote-1:opencode" || item.Permission.SessionID != "child") {
			t.Fatalf("remote routing: %+v", item)
		}
	}
	if permission.Platform != "opencode" {
		t.Fatal("mutated owner-local permission")
	}
}

func TestInboxHTTPListAndMutations(t *testing.T) {
	srv := testServer(t)
	item, err := srv.stateDB.CreateSessionInboxItem(t.Context(), "title", "body", state.InboxGeneral, nil)
	if err != nil {
		t.Fatal(err)
	}
	mux := mustRoutes(t, srv)

	list := httptest.NewRecorder()
	mux.ServeHTTP(list, httptest.NewRequest(http.MethodGet, "/api/inbox", nil))
	if list.Code != http.StatusOK {
		t.Fatalf("list status = %d, want 200", list.Code)
	}
	var response struct {
		Items       []inbox.ItemView `json:"items"`
		UnreadTotal int              `json:"unreadTotal"`
	}
	if err := json.Unmarshal(list.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if len(response.Items) != 1 || response.Items[0].RemoteID != "local" || response.UnreadTotal != 0 {
		t.Fatalf("list response = %+v", response)
	}

	read := httptest.NewRecorder()
	body := bytes.NewBufferString(`{"remoteId":"local","id":"` + item.ID + `"}`)
	mux.ServeHTTP(read, httptest.NewRequest(http.MethodPost, "/api/inbox/open", body))
	if read.Code != http.StatusNoContent {
		t.Fatalf("open status = %d, want 204", read.Code)
	}
	for range 2 {
		unread := httptest.NewRecorder()
		body = bytes.NewBufferString(`{"remoteId":"local","id":"` + item.ID + `"}`)
		mux.ServeHTTP(unread, httptest.NewRequest(http.MethodPost, "/api/inbox/unread", body))
		if unread.Code != http.StatusNoContent {
			t.Fatalf("unread status = %d, want 204", unread.Code)
		}
	}
	var count int
	if err := srv.stateDB.SQL().QueryRowContext(t.Context(), `SELECT count(*) FROM inbox_item WHERE read_at IS NULL AND archived_at IS NULL`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("unread count = %d, %v; want 1", count, err)
	}

	archive := httptest.NewRecorder()
	body = bytes.NewBufferString(`{"remoteId":"local","ids":["` + item.ID + `","` + item.ID + `"]}`)
	mux.ServeHTTP(archive, httptest.NewRequest(http.MethodPost, "/api/inbox/archive", body))
	if archive.Code != http.StatusNoContent {
		t.Fatalf("archive duplicate status = %d, want 204", archive.Code)
	}
	items, err := srv.stateDB.ListInboxItems(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 0 {
		t.Fatalf("active items after duplicate archive = %+v", items)
	}
	archivedList := httptest.NewRecorder()
	mux.ServeHTTP(archivedList, httptest.NewRequest(http.MethodGet, "/api/inbox?archived=true", nil))
	if archivedList.Code != http.StatusOK {
		t.Fatalf("archived list = %d", archivedList.Code)
	}
	if err := json.Unmarshal(archivedList.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if len(response.Items) != 1 || response.Items[0].ID != item.ID || response.Items[0].ArchivedAt == 0 || response.UnreadTotal != 0 {
		t.Fatalf("archived response = %+v", response)
	}
}

func TestInboxHTTPPinsItemsAboveNewerMessages(t *testing.T) {
	srv := testServer(t)
	useInboxRemotes(srv, []string{"local", "laptop"}, func(_ context.Context, source string) ([]state.InboxItem, error) {
		return []state.InboxItem{{ID: "same-id", Title: source, Body: "body", CreatedAt: map[string]int64{"local": 2, "laptop": 1}[source]}}, nil
	})
	mux := mustRoutes(t, srv)
	pin := httptest.NewRecorder()
	mux.ServeHTTP(pin, httptest.NewRequest(http.MethodPost, "/api/inbox/pin", bytes.NewBufferString(`{"remoteId":"laptop","id":"same-id","pinned":true}`)))
	if pin.Code != http.StatusNoContent {
		t.Fatalf("pin status = %d, want 204: %s", pin.Code, pin.Body.String())
	}

	list := httptest.NewRecorder()
	mux.ServeHTTP(list, httptest.NewRequest(http.MethodGet, "/api/inbox", nil))
	var response struct {
		Items []inbox.ItemView `json:"items"`
	}
	if err := json.Unmarshal(list.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if len(response.Items) != 2 || response.Items[0].RemoteID != "laptop" || !response.Items[0].Pinned || response.Items[1].Pinned {
		t.Fatalf("items = %+v", response.Items)
	}

	unpin := httptest.NewRecorder()
	mux.ServeHTTP(unpin, httptest.NewRequest(http.MethodPost, "/api/inbox/pin", bytes.NewBufferString(`{"remoteId":"laptop","id":"same-id","pinned":false}`)))
	if unpin.Code != http.StatusNoContent {
		t.Fatalf("unpin status = %d, want 204", unpin.Code)
	}
}

func TestInboxHTTPRejectsMalformedRequests(t *testing.T) {
	srv := testServer(t)
	mux := mustRoutes(t, srv)
	for _, tc := range []struct {
		path string
		body string
	}{
		{"/api/inbox/open", "{"},
		{"/api/inbox/unread", "{"},
		{"/api/inbox/unread", `{}`},
		{"/api/inbox/pin", `{}`},
		{"/api/inbox/archive", `{"items":[{"id":"x"}]}`},
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, tc.path, bytes.NewBufferString(tc.body)))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s status = %d, want 400", tc.path, rec.Code)
		}
	}
}

// A mutation aimed at a disconnected owner fails closed and never touches
// the hub's identically-keyed local items.
func TestInboxHTTPUnavailableOwnerDoesNotFallbackLocally(t *testing.T) {
	srv := testServer(t)
	unread, err := srv.stateDB.CreateSessionInboxItem(t.Context(), "keep", "body", state.InboxGeneral, nil)
	if err != nil {
		t.Fatal(err)
	}
	read, err := srv.stateDB.CreateSessionInboxItem(t.Context(), "keep read", "body", state.InboxGeneral, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.stateDB.MarkInboxItemRead(t.Context(), read.ID); err != nil {
		t.Fatal(err)
	}
	mux := mustRoutes(t, srv)
	for path, body := range map[string]string{
		"/api/inbox/open":   `{"remoteId":"gone","id":"` + unread.ID + `"}`,
		"/api/inbox/unread": `{"remoteId":"gone","id":"` + read.ID + `"}`,
		"/api/inbox/pin":    `{"remoteId":"gone","id":"item","pinned":true}`,
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body)))
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s: unavailable owner status = %d, want 503", path, rec.Code)
		}
	}
	items, err := srv.stateDB.ListInboxItems(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("items = %+v, want both local items", items)
	}
	for _, it := range items {
		if (it.ID == unread.ID) != (it.ReadAt == 0) {
			t.Fatalf("local item changed after unavailable owner: %+v", items)
		}
	}
	pinned, err := srv.stateDB.PinnedInboxItems(t.Context())
	if err != nil || len(pinned) != 0 {
		t.Fatalf("pins = %+v, %v", pinned, err)
	}
}

// fakeInboxRemotes lists canned sources and items; mutations go to the
// local store, as they did before remotes existed.
type fakeInboxRemotes struct {
	store   *state.DB
	sources []string
	items   func(context.Context, string) ([]state.InboxItem, error)
}

func (f *fakeInboxRemotes) InboxSources() []string { return f.sources }
func (f *fakeInboxRemotes) InboxItems(ctx context.Context, source string) ([]state.InboxItem, error) {
	return f.items(ctx, source)
}
func (f *fakeInboxRemotes) ArchivedInboxItems(ctx context.Context, _ string) ([]state.InboxItem, error) {
	return f.store.ListArchivedInboxItems(ctx)
}
func (f *fakeInboxRemotes) ProbeInboxItems(ctx context.Context, source string, archived bool) ([]state.InboxItem, error) {
	if archived {
		return f.ArchivedInboxItems(ctx, source)
	}
	return f.InboxItems(ctx, source)
}
func (f *fakeInboxRemotes) PageInboxItems(ctx context.Context, source string, archived bool) ([]state.InboxItem, error) {
	return f.ProbeInboxItems(ctx, source, archived)
}
func (f *fakeInboxRemotes) InboxItemPage(ctx context.Context, _ string, archived bool, before *state.InboxCursor, limit int) ([]state.InboxItem, bool, error) {
	items, err := f.store.ListInboxItemPage(ctx, archived, before, limit+1)
	if err != nil || len(items) <= limit {
		return items, false, err
	}
	return items[:limit], true, nil
}
func (f *fakeInboxRemotes) InboxItem(ctx context.Context, _ string, id string) (state.InboxItem, bool, error) {
	return f.store.GetInboxItem(ctx, id)
}
func (f *fakeInboxRemotes) MarkInboxItemRead(ctx context.Context, _, id string) error {
	return f.store.MarkInboxItemRead(ctx, id)
}
func (f *fakeInboxRemotes) MarkInboxItemUnread(ctx context.Context, _, id string) error {
	return f.store.MarkInboxItemUnread(ctx, id)
}
func (f *fakeInboxRemotes) ArchiveInboxItems(ctx context.Context, _ string, ids []string) error {
	return f.store.ArchiveInboxItems(ctx, ids)
}

// useInboxRemotes builds the server's Inbox over canned remote listings; it
// must run before anything else reaches the Inbox module.
func useInboxRemotes(s *Server, sources []string, items func(context.Context, string) ([]state.InboxItem, error)) {
	remotes := &fakeInboxRemotes{store: s.stateDB, sources: sources, items: items}
	s.inboxMod.set(s.newInboxModule(func() inbox.Remotes { return remotes }))
}

// serveInbox serves the Inbox module's routes without the login guard.
func (s *Server) serveInbox(w http.ResponseWriter, r *http.Request) {
	moduletest.Mount(s.inboxModule()).ServeHTTP(w, r)
}
