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
	"time"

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
	// archivePageTimeout leaves an owner predating archive pages time to send
	// its whole archive; current owners answer within their own reply bound.
	archivePageTimeout = 15 * time.Second
)

type sourcePage struct {
	source string
	items  []state.InboxItem
	more   bool
	err    error
}

// pageCursor is the merge key of the last item on a page. The owner breaks
// ties between owners holding the same item key and archive time.
type pageCursor struct {
	ArchivedAt int64  `json:"archivedAt"`
	ID         string `json:"id"`
	RemoteID   string `json:"remoteId,omitempty"`
}

// bound translates the cursor into one owner's strict bound. Owners sorted
// after the cursor's owner still owe items with an equal key; appending NUL
// yields the smallest ID above it, which admits exactly that key.
func (c *pageCursor) bound(source string) *state.ArchiveCursor {
	if c == nil {
		return nil
	}
	if source < c.RemoteID {
		return &state.ArchiveCursor{ArchivedAt: c.ArchivedAt, ID: c.ID + "\x00"}
	}
	return &state.ArchiveCursor{ArchivedAt: c.ArchivedAt, ID: c.ID}
}

// parsePageRequest reads the optional archive page bounds. An absent limit
// keeps the legacy unpaged list for older clients.
func parsePageRequest(r *http.Request) (limit int, before *pageCursor, paged bool, err error) {
	q := r.URL.Query()
	if !q.Has("limit") && !q.Has("before") {
		return 0, nil, false, nil
	}
	if q.Get("archived") != "true" {
		return 0, nil, true, errors.New("only the archive is paged")
	}
	limit = defaultPageSize
	if raw := q.Get("limit"); raw != "" {
		if limit, err = strconv.Atoi(raw); err != nil || limit < 1 {
			return 0, nil, true, errors.New("invalid limit")
		}
		limit = min(limit, maxPageSize)
	}
	if raw := q.Get("before"); raw != "" {
		before = &pageCursor{}
		data, decodeErr := base64.RawURLEncoding.DecodeString(raw)
		// A cursor without an archive time comes from the earlier creation-time
		// order; rejecting it makes the browser restart instead of ending early.
		if decodeErr != nil || json.Unmarshal(data, before) != nil || before.ID == "" || before.ArchivedAt <= 0 {
			return 0, nil, true, errors.New("invalid cursor")
		}
	}
	return limit, before, true, nil
}

func encodeCursor(item ItemView) string {
	data, _ := json.Marshal(pageCursor{ArchivedAt: item.ArchivedAt, ID: item.ID, RemoteID: item.RemoteID})
	return base64.RawURLEncoding.EncodeToString(data)
}

func (m *Module) archivePage(ctx context.Context, source string, before *state.ArchiveCursor, limit int) ([]state.InboxItem, bool, error) {
	if r := m.remotes(); r != nil {
		return r.ArchivedInboxPage(ctx, source, before, limit)
	}
	if source != "local" {
		return nil, false, platforms.ErrRemoteOffline
	}
	items, err := m.Store.ListArchivedInboxPage(ctx, before, limit+1)
	if err != nil || len(items) <= limit {
		return items, false, err
	}
	return items[:limit], true, nil
}

// handleArchivePage lists one page of archived items after the cursor, most
// recently archived first, across every owner. Archiving happens once, so new
// items only appear at the start and a refresh of the first page finds them.
// Pinned items keep their flag but are not floated, because a page cannot see
// pins on later pages. A failed owner fails the page, since skipping it would
// move the cursor past its items; an owner too old to page a large archive is
// left out of every page and named in unavailableRemotes.
func (m *Module) handleArchivePage(w http.ResponseWriter, r *http.Request, before *pageCursor, limit int) {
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
				ctx, cancel = context.WithTimeout(ctx, archivePageTimeout)
				defer cancel()
			}
			items, more, err := m.archivePage(ctx, source, before.bound(source), limit)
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
	items, unavailable := []ItemView{}, []string{}
	// An owner with more items only vouches for what it returned: nothing
	// older than its last item may be listed before its next page is read.
	var cutoff *ItemView
	for _, result := range results {
		if result.err != nil {
			if result.source == "local" {
				httpx.ServerError(w, "listing Inbox items", result.err)
				return
			}
			if errors.Is(result.err, state.ErrInboxArchiveTooLarge) {
				unavailable = append(unavailable, result.source)
				continue
			}
			m.logRemotePageFailure(r, result.source, result.err)
			httpx.WriteJSONStatus(w, http.StatusBadGateway, map[string]any{"error": map[string]string{
				"code": "remote_unavailable", "remoteId": result.source, "message": "remote " + result.source + " did not answer"}})
			return
		}
		start := len(items)
		for _, item := range result.items {
			items = append(items, m.itemView(result.source, item, pinned))
		}
		if result.more && len(items) > start {
			last := items[len(items)-1]
			if cutoff == nil || newerArchived(last, *cutoff) {
				cutoff = &last
			}
		}
	}
	sort.Slice(items, func(i, j int) bool { return newerArchived(items[i], items[j]) })
	more := cutoff != nil
	if cutoff != nil {
		end := sort.Search(len(items), func(i int) bool { return newerArchived(*cutoff, items[i]) })
		items = items[:end]
	}
	if len(items) > limit {
		items, more = items[:limit], true
	}
	response := map[string]any{"items": items, "unreadTotal": 0, "unavailableRemotes": unavailable}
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

// newerArchived orders the archive: most recently archived first, then by key.
func newerArchived(a, b ItemView) bool {
	if a.ArchivedAt != b.ArchivedAt {
		return a.ArchivedAt > b.ArchivedAt
	}
	if a.ID != b.ID {
		return a.ID > b.ID
	}
	return a.RemoteID > b.RemoteID
}

func (m *Module) logRemotePageFailure(r *http.Request, source string, err error) {
	st, ok := status.FromError(err)
	if !ok {
		st = status.FromContextError(err)
	}
	if r.Context().Err() == nil && !errors.Is(err, platforms.ErrRemoteOffline) && st.Code() != codes.Canceled {
		log.WithFields(log.Fields{"remote_id": source, "code": st.Code()}).Warn("could not read remote Inbox archive page")
	}
}

// handleInboxItem reads one item from its owner, so a link to an archived
// message opens without loading every page before it.
func (m *Module) handleInboxItem(w http.ResponseWriter, r *http.Request) {
	source, id := r.URL.Query().Get("remoteId"), r.URL.Query().Get("id")
	if source == "" || id == "" {
		http.Error(w, "id and remoteId are required", http.StatusBadRequest)
		return
	}
	if !m.inboxOwnerAvailable(source) {
		writeInboxOwnerError(w, source)
		return
	}
	ctx := r.Context()
	if source != "local" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, remoteTimeout)
		defer cancel()
	}
	var item state.InboxItem
	var found bool
	var err error
	if remotes := m.remotes(); remotes != nil {
		item, found, err = remotes.InboxItem(ctx, source, id)
	} else {
		item, found, err = m.Store.GetInboxItem(ctx, id)
	}
	if errors.Is(err, state.ErrInboxItemLookupUnsupported) {
		httpx.WriteJSONStatus(w, http.StatusNotImplemented, map[string]any{"error": map[string]string{
			"code": "remote_outdated", "remoteId": source, "message": "remote " + source + " must be updated to open this message"}})
		return
	}
	if err != nil {
		httpx.ServerError(w, "reading Inbox item", err)
		return
	}
	if !found {
		http.Error(w, "Inbox item not found", http.StatusNotFound)
		return
	}
	pinned, err := m.Store.PinnedInboxItems(r.Context())
	if err != nil {
		httpx.ServerError(w, "listing pinned Inbox items", err)
		return
	}
	httpx.WriteJSON(w, m.itemView(source, m.inboxSessionContext(ctx, source, []state.InboxItem{item})[0], pinned))
}
