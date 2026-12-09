package inbox

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/module/moduletest"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
)

type pageResponse struct {
	Items      []ItemView `json:"items"`
	NextCursor string     `json:"nextCursor"`
}

func readPage(t *testing.T, h http.Handler, query string) pageResponse {
	t.Helper()
	w := moduletest.Do(h, http.MethodGet, "/api/inbox?"+query, "", "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s = %d %s", query, w.Code, w.Body)
	}
	var page pageResponse
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	return page
}

// walkArchive follows nextCursor until the archive is exhausted.
func walkArchive(t *testing.T, h http.Handler, limit int) (keys []string, pages int) {
	t.Helper()
	cursor := ""
	for pages = 1; pages < 100; pages++ {
		query := url.Values{"archived": {"true"}, "limit": {fmt.Sprint(limit)}}
		if cursor != "" {
			query.Set("before", cursor)
		}
		page := readPage(t, h, query.Encode())
		if len(page.Items) > limit {
			t.Fatalf("page %d has %d items, limit %d", pages, len(page.Items), limit)
		}
		for _, item := range page.Items {
			keys = append(keys, item.RemoteID+":"+item.ID)
		}
		if page.NextCursor == "" {
			return keys, pages
		}
		cursor = page.NextCursor
	}
	t.Fatal("archive paging did not terminate")
	return nil, 0
}

func TestArchivedInboxPagesLocalItemsByArchiveTime(t *testing.T) {
	d := statetest.Open(t)
	for i := 1; i <= 5; i++ {
		// A permission resolved long after it was asked is archived last.
		if _, err := d.SQL().ExecContext(t.Context(), `INSERT INTO inbox_item (id, title, body, created_at, archived_at, category, permission_json, session_json)
			VALUES (?, 'title', 'body', ?, ?, 'general', '', '')`, fmt.Sprintf("item-%d", i), i, 10-i); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.SQL().ExecContext(t.Context(), `INSERT INTO inbox_item (id, title, body, created_at, category, permission_json, session_json)
		VALUES ('active', 'title', 'body', 9, 'general', '', '')`); err != nil {
		t.Fatal(err)
	}
	h := moduletest.Mount(NewModule(Deps{Store: d}))
	keys, pages := walkArchive(t, h, 2)
	want := []string{"local:item-1", "local:item-2", "local:item-3", "local:item-4", "local:item-5"}
	if fmt.Sprint(keys) != fmt.Sprint(want) || pages != 3 {
		t.Fatalf("walked %v in %d pages, want %v in 3", keys, pages, want)
	}
	for _, query := range []string{"archived=true&limit=2&before=not-a-cursor", "archived=true&limit=0", "archived=true&limit=many", "archived=true&before=e30", "limit=2",
		"archived=true&limit=2&before=" + base64.RawURLEncoding.EncodeToString([]byte(`{"createdAt":3,"id":"item-3","remoteId":"local"}`))} {
		if w := moduletest.Do(h, http.MethodGet, "/api/inbox?"+query, "", ""); w.Code != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want 400", query, w.Code)
		}
	}
	if page := readPage(t, h, "archived=true&limit=500"); len(page.Items) != 5 || page.NextCursor != "" {
		t.Fatalf("oversized limit page = %d items, cursor %q", len(page.Items), page.NextCursor)
	}
	if all := readPage(t, h, "archived=true"); len(all.Items) != 5 || all.NextCursor != "" {
		t.Fatalf("unpaged archive = %d items, cursor %q", len(all.Items), all.NextCursor)
	}
}

// pagedRemotes serves canned archives; maxPage simulates an owner that
// returns short pages, as a remote does after halving an oversized reply.
type pagedRemotes struct {
	Remotes
	items   map[string][]state.InboxItem
	maxPage map[string]int
	failing string
	tooOld  string
	sources []string
}

func (r *pagedRemotes) InboxSources() []string {
	if r.sources != nil {
		return r.sources
	}
	return []string{"local", "laptop", "server"}
}

func (r *pagedRemotes) InboxItem(_ context.Context, source, id string) (state.InboxItem, bool, error) {
	if source == r.failing {
		return state.InboxItem{}, false, errors.New("owner unavailable")
	}
	if source == r.tooOld {
		return state.InboxItem{}, false, state.ErrInboxItemLookupUnsupported
	}
	for _, item := range r.items[source] {
		if item.ID == id {
			return item, true, nil
		}
	}
	return state.InboxItem{}, false, nil
}

func (r *pagedRemotes) ArchivedInboxPage(_ context.Context, source string, before *state.ArchiveCursor, limit int) ([]state.InboxItem, bool, error) {
	if source == r.failing {
		return nil, false, errors.New("owner unavailable")
	}
	if source == r.tooOld {
		return nil, false, fmt.Errorf("%w: oversized", state.ErrInboxArchiveTooLarge)
	}
	if n := r.maxPage[source]; n > 0 && n < limit {
		limit = n
	}
	var page []state.InboxItem
	for _, item := range r.items[source] {
		if before.Before(item) {
			page = append(page, item)
		}
	}
	if len(page) > limit {
		return page[:limit], true, nil
	}
	return page, false, nil
}

func TestArchivedInboxPagesMergeOwnersWithoutSkippingItems(t *testing.T) {
	remotes := &pagedRemotes{items: map[string][]state.InboxItem{}, maxPage: map[string]int{"laptop": 1}}
	var want []string
	for i := 30; i >= 1; i-- {
		source := []string{"local", "laptop", "server"}[i%3]
		if i%7 == 0 {
			source = "laptop"
		}
		item := state.InboxItem{ID: fmt.Sprintf("item-%02d", i), Title: "title", Body: "body", CreatedAt: int64(i), ArchivedAt: int64(i)}
		remotes.items[source] = append(remotes.items[source], item)
		want = append(want, source+":"+item.ID)
	}
	for _, items := range remotes.items {
		sort.Slice(items, func(i, j int) bool { return items[i].ArchivedAt > items[j].ArchivedAt })
	}
	h := moduletest.Mount(NewModule(Deps{Store: statetest.Open(t), Remotes: func() Remotes { return remotes }}))
	keys, _ := walkArchive(t, h, 4)
	if fmt.Sprint(keys) != fmt.Sprint(want) {
		t.Fatalf("walked\n%v\nwant\n%v", keys, want)
	}
}

func TestArchivedInboxPageFailsWhenLocalOwnerFails(t *testing.T) {
	remotes := &pagedRemotes{failing: "local"}
	h := moduletest.Mount(NewModule(Deps{Store: statetest.Open(t), Remotes: func() Remotes { return remotes }}))
	if w := moduletest.Do(h, http.MethodGet, "/api/inbox?archived=true&limit=10", "", ""); w.Code != http.StatusInternalServerError {
		t.Fatalf("local failure status = %d, want 500", w.Code)
	}
}

func TestArchivedInboxPageRetriesAFailedOwnerAtTheSameBoundary(t *testing.T) {
	remotes := &pagedRemotes{items: map[string][]state.InboxItem{}, sources: []string{"local", "laptop"}}
	for i := 4; i >= 1; i-- {
		remotes.items["laptop"] = append(remotes.items["laptop"], state.InboxItem{ID: fmt.Sprintf("item-%d", i), ArchivedAt: int64(i)})
	}
	h := moduletest.Mount(NewModule(Deps{Store: statetest.Open(t), Remotes: func() Remotes { return remotes }}))
	first := readPage(t, h, "archived=true&limit=2")
	remotes.failing = "laptop"
	next := "/api/inbox?archived=true&limit=2&before=" + first.NextCursor
	if w := moduletest.Do(h, http.MethodGet, next, "", ""); w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), `"remoteId":"laptop"`) {
		t.Fatalf("failed owner page = %d %s, want 502 naming the owner", w.Code, w.Body)
	}
	remotes.failing = ""
	if page := readPage(t, h, strings.TrimPrefix(next, "/api/inbox?")); len(page.Items) != 2 || page.Items[0].ID != "item-2" {
		t.Fatalf("retried page = %+v", page.Items)
	}
}

func TestArchivedInboxCursorKeepsOwnersWithTheSameItemKey(t *testing.T) {
	remotes := &pagedRemotes{items: map[string][]state.InboxItem{}}
	var want []string
	for _, source := range []string{"server", "local", "laptop"} {
		for _, id := range []string{"b", "a"} {
			remotes.items[source] = append(remotes.items[source], state.InboxItem{ID: id, CreatedAt: 1, ArchivedAt: 5})
		}
	}
	for _, id := range []string{"b", "a"} {
		for _, source := range []string{"server", "local", "laptop"} {
			want = append(want, source+":"+id)
		}
	}
	h := moduletest.Mount(NewModule(Deps{Store: statetest.Open(t), Remotes: func() Remotes { return remotes }}))
	for _, limit := range []int{1, 2, 4} {
		if keys, _ := walkArchive(t, h, limit); fmt.Sprint(keys) != fmt.Sprint(want) {
			t.Fatalf("limit %d walked %v, want %v", limit, keys, want)
		}
	}
}

func TestInboxStoreBoundAdmitsTheEqualKey(t *testing.T) {
	d := statetest.Open(t)
	if _, err := d.SQL().ExecContext(t.Context(), `INSERT INTO inbox_item (id, title, body, created_at, archived_at, category, permission_json, session_json)
		VALUES ('same', 'title', 'body', 5, 5, 'general', '', '')`); err != nil {
		t.Fatal(err)
	}
	for bound, want := range map[string]int{"same": 0, (&pageCursor{ArchivedAt: 5, ID: "same", RemoteID: "z"}).bound("a").ID: 1} {
		items, err := d.ListArchivedInboxPage(t.Context(), &state.ArchiveCursor{ArchivedAt: 5, ID: bound}, 10)
		if err != nil || len(items) != want {
			t.Fatalf("bound %q returned %d items, %v; want %d", bound, len(items), err, want)
		}
	}
}

func TestInboxItemReadsOneMessageFromItsOwner(t *testing.T) {
	d := statetest.Open(t)
	item, err := d.CreateSessionInboxItem(t.Context(), "local", "body", state.InboxGeneral, nil)
	if err != nil {
		t.Fatal(err)
	}
	local := moduletest.Mount(NewModule(Deps{Store: d}))
	remotes := &pagedRemotes{items: map[string][]state.InboxItem{"laptop": {{ID: "old", Title: "remote", CreatedAt: 1, ArchivedAt: 2}}}}
	remote := moduletest.Mount(NewModule(Deps{Store: d, Remotes: func() Remotes { return remotes }}))
	for _, tc := range []struct {
		name   string
		h      http.Handler
		query  string
		status int
		want   string
	}{
		{"local", local, "remoteId=local&id=" + item.ID, http.StatusOK, `"title":"local"`},
		{"remote", remote, "remoteId=laptop&id=old", http.StatusOK, `"remoteId":"laptop"`},
		{"missing", remote, "remoteId=laptop&id=gone", http.StatusNotFound, ""},
		{"unknown owner", local, "remoteId=laptop&id=old", http.StatusServiceUnavailable, ""},
		{"no id", local, "remoteId=local", http.StatusBadRequest, ""},
		{"outdated owner", remote, "remoteId=server&id=old", http.StatusNotImplemented, `"code":"remote_outdated"`},
	} {
		remotes.tooOld = "server"
		w := moduletest.Do(tc.h, http.MethodGet, "/api/inbox/item?"+tc.query, "", "")
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.want) {
			t.Errorf("%s: %d %s", tc.name, w.Code, w.Body)
		}
	}
	remotes.failing = "laptop"
	if w := moduletest.Do(remote, http.MethodGet, "/api/inbox/item?remoteId=laptop&id=old", "", ""); w.Code != http.StatusInternalServerError {
		t.Fatalf("failed owner = %d", w.Code)
	}
}

func TestArchivedInboxLeavesOutOwnersTooOldToPage(t *testing.T) {
	remotes := &pagedRemotes{items: map[string][]state.InboxItem{"laptop": {{ID: "kept", ArchivedAt: 2}, {ID: "older", ArchivedAt: 1}}}, tooOld: "server"}
	h := moduletest.Mount(NewModule(Deps{Store: statetest.Open(t), Remotes: func() Remotes { return remotes }}))
	keys, _ := walkArchive(t, h, 1)
	if fmt.Sprint(keys) != "[laptop:kept laptop:older]" {
		t.Fatalf("walked %v", keys)
	}
	w := moduletest.Do(h, http.MethodGet, "/api/inbox?archived=true&limit=1", "", "")
	if !strings.Contains(w.Body.String(), `"unavailableRemotes":["server"]`) {
		t.Fatalf("page does not name the skipped owner: %s", w.Body)
	}
}
