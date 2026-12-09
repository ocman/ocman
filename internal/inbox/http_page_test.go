package inbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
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

func TestArchivedInboxPagesLocalItemsNewestFirst(t *testing.T) {
	d := statetest.Open(t)
	for i := 1; i <= 5; i++ {
		if _, err := d.SQL().ExecContext(t.Context(), `INSERT INTO inbox_item (id, title, body, created_at, archived_at, category, permission_json, session_json)
			VALUES (?, 'title', 'body', ?, ?, 'general', '', '')`, fmt.Sprintf("item-%d", i), i, i); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.SQL().ExecContext(t.Context(), `INSERT INTO inbox_item (id, title, body, created_at, category, permission_json, session_json)
		VALUES ('active', 'title', 'body', 9, 'general', '', '')`); err != nil {
		t.Fatal(err)
	}
	h := moduletest.Mount(NewModule(Deps{Store: d}))
	keys, pages := walkArchive(t, h, 2)
	want := []string{"local:item-5", "local:item-4", "local:item-3", "local:item-2", "local:item-1"}
	if fmt.Sprint(keys) != fmt.Sprint(want) || pages != 3 {
		t.Fatalf("walked %v in %d pages, want %v in 3", keys, pages, want)
	}
	for _, query := range []string{"limit=2&before=not-a-cursor", "limit=0", "limit=many", "before=e30"} {
		if w := moduletest.Do(h, http.MethodGet, "/api/inbox?archived=true&"+query, "", ""); w.Code != http.StatusBadRequest {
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
}

func (r *pagedRemotes) InboxSources() []string {
	return []string{"local", "laptop", "server", "offline"}
}

func (r *pagedRemotes) InboxItemPage(_ context.Context, source string, archived bool, before *state.InboxCursor, limit int) ([]state.InboxItem, bool, error) {
	if !archived {
		return nil, false, errors.New("unexpected active read")
	}
	if source == r.failing {
		return nil, false, errors.New("owner unavailable")
	}
	if n := r.maxPage[source]; n > 0 && n < limit {
		limit = n
	}
	var page []state.InboxItem
	for _, item := range r.items[source] {
		if before == nil || item.CreatedAt < before.CreatedAt || item.CreatedAt == before.CreatedAt && item.ID < before.ID {
			page = append(page, item)
		}
	}
	if len(page) > limit {
		return page[:limit], true, nil
	}
	return page, false, nil
}

func TestArchivedInboxPagesMergeOwnersWithoutSkippingItems(t *testing.T) {
	remotes := &pagedRemotes{items: map[string][]state.InboxItem{}, maxPage: map[string]int{"laptop": 1}, failing: "offline"}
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
		sort.Slice(items, func(i, j int) bool { return items[i].CreatedAt > items[j].CreatedAt })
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
