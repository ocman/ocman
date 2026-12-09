package inbox

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"sync"

	log "github.com/sirupsen/logrus"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

const (
	defaultPageSize = 50
	// maxPageSize matches the largest page a remote owner serves in one reply.
	maxPageSize = 100
)

type sourcePage struct {
	source string
	items  []state.InboxItem
	more   bool
	err    error
}

// parsePageRequest reads the optional page bounds. An absent limit keeps the
// legacy unpaged list for older clients.
func parsePageRequest(r *http.Request) (limit int, before *state.InboxCursor, paged bool, err error) {
	q := r.URL.Query()
	if !q.Has("limit") && !q.Has("before") {
		return 0, nil, false, nil
	}
	limit = defaultPageSize
	if raw := q.Get("limit"); raw != "" {
		if limit, err = strconv.Atoi(raw); err != nil || limit < 1 {
			return 0, nil, true, errors.New("invalid limit")
		}
		limit = min(limit, maxPageSize)
	}
	if raw := q.Get("before"); raw != "" {
		before = &state.InboxCursor{}
		data, decodeErr := base64.RawURLEncoding.DecodeString(raw)
		if decodeErr != nil || json.Unmarshal(data, before) != nil || before.ID == "" {
			return 0, nil, true, errors.New("invalid cursor")
		}
	}
	return limit, before, true, nil
}

func encodeCursor(item ItemView) string {
	data, _ := json.Marshal(state.InboxCursor{CreatedAt: item.CreatedAt, ID: item.ID})
	return base64.RawURLEncoding.EncodeToString(data)
}

func (m *Module) inboxItemPage(ctx context.Context, source string, archived bool, before *state.InboxCursor, limit int) ([]state.InboxItem, bool, error) {
	if r := m.remotes(); r != nil {
		return r.InboxItemPage(ctx, source, archived, before, limit)
	}
	if source != "local" {
		return nil, false, platforms.ErrRemoteOffline
	}
	items, err := m.Store.ListInboxItemPage(ctx, archived, before, limit+1)
	if err != nil || len(items) <= limit {
		return items, false, err
	}
	return items[:limit], true, nil
}

// handleInboxPage lists one page of items older than the cursor, newest
// first, across every owner. Pinned items keep their flag but are not
// floated, because a page cannot see pins on later pages.
func (m *Module) handleInboxPage(w http.ResponseWriter, r *http.Request, archived bool, before *state.InboxCursor, limit int) {
	sources := m.inboxSources()
	results := make([]sourcePage, len(sources))
	slots := make(chan struct{}, fanoutLimit)
	var wg sync.WaitGroup
	for i, source := range sources {
		wg.Go(func() {
			ctx := r.Context()
			if !acquireInboxSlot(ctx, slots) {
				results[i] = sourcePage{source: source, err: ctx.Err()}
				return
			}
			defer func() { <-slots }()
			if source != "local" {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, remoteTimeout)
				defer cancel()
			}
			items, more, err := m.inboxItemPage(ctx, source, archived, before, limit)
			if err == nil {
				items = m.inboxSessionContext(ctx, source, items)
			}
			results[i] = sourcePage{source, items, more, err}
		})
	}
	wg.Wait()
	pinned, err := m.Store.PinnedInboxItems(r.Context())
	if err != nil {
		httpx.ServerError(w, "listing pinned Inbox items", err)
		return
	}
	items := []ItemView{}
	// An owner with more items only vouches for what it returned: nothing
	// older than its last item may be listed before its next page is read.
	var cutoff *ItemView
	for _, result := range results {
		if result.err != nil {
			if result.source == "local" {
				httpx.ServerError(w, "listing Inbox items", result.err)
				return
			}
			m.logOmittedSource(r, result.source, archived, result.err)
			continue
		}
		start := len(items)
		for _, item := range result.items {
			items = append(items, m.itemView(result.source, item, pinned))
		}
		if result.more && len(items) > start {
			last := items[len(items)-1]
			if cutoff == nil || newerItem(last, *cutoff) {
				cutoff = &last
			}
		}
	}
	sort.Slice(items, func(i, j int) bool { return newerItem(items[i], items[j]) })
	more := cutoff != nil
	if cutoff != nil {
		end := sort.Search(len(items), func(i int) bool { return newerItem(*cutoff, items[i]) })
		items = items[:end]
	}
	if len(items) > limit {
		items, more = items[:limit], true
	}
	response := map[string]any{"items": items, "unreadTotal": 0}
	if more && len(items) > 0 {
		response["nextCursor"] = encodeCursor(items[len(items)-1])
	}
	if m.InstanceID != nil {
		response["localInstanceId"] = m.InstanceID()
	}
	httpx.WriteConditionalJSON(w, r, response)
}

// newerItem orders the unpinned Inbox list: newest first, then by key.
func newerItem(a, b ItemView) bool {
	if a.CreatedAt != b.CreatedAt {
		return a.CreatedAt > b.CreatedAt
	}
	if a.ID != b.ID {
		return a.ID > b.ID
	}
	return a.RemoteID > b.RemoteID
}

func (m *Module) logOmittedSource(r *http.Request, source string, archived bool, err error) {
	st, ok := status.FromError(err)
	if !ok {
		st = status.FromContextError(err)
	}
	if r.Context().Err() == nil && !errors.Is(err, platforms.ErrRemoteOffline) && st.Code() != codes.Canceled {
		log.WithFields(log.Fields{"remote_id": source, "archived": archived, "code": st.Code()}).Warn("omitting remote from Inbox page")
	}
}
