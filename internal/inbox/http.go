package inbox

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

// ItemView is one Inbox item as listed, tagged with its owning machine.
type ItemView struct {
	ID         string                 `json:"id"`
	Title      string                 `json:"title"`
	Body       string                 `json:"body"`
	CreatedAt  int64                  `json:"createdAt"`
	ReadAt     int64                  `json:"readAt,omitempty"`
	ArchivedAt int64                  `json:"archivedAt,omitempty"`
	RemoteID   string                 `json:"remoteId"`
	Category   string                 `json:"category"`
	Permission *state.InboxPermission `json:"permission,omitempty"`
	Session    *state.InboxSession    `json:"session,omitempty"`
	Pinned     bool                   `json:"pinned"`
	PinnedAt   int64                  `json:"pinnedAt,omitempty"`
}

type inboxRef struct {
	ID       string `json:"id"`
	RemoteID string `json:"remoteId"`
}
type inboxMutationRequest struct {
	ID       string     `json:"id"`
	RemoteID string     `json:"remoteId"`
	IDs      []string   `json:"ids"`
	Items    []inboxRef `json:"items"`
}

func (m *Module) remotes() Remotes {
	if m.Remotes == nil {
		return nil
	}
	return m.Remotes()
}

func (m *Module) inboxSources() []string {
	if r := m.remotes(); r != nil {
		return r.InboxSources()
	}
	return []string{"local"}
}

func (m *Module) inboxItems(ctx context.Context, source string, archived bool) ([]state.InboxItem, error) {
	if r := m.remotes(); r != nil {
		if archived {
			return r.ArchivedInboxItems(ctx, source)
		}
		return r.InboxItems(ctx, source)
	}
	if source != "local" {
		return nil, platforms.ErrRemoteOffline
	}
	if archived {
		return m.Store.ListArchivedInboxItems(ctx)
	}
	return m.Store.ListInboxItems(ctx)
}

func (m *Module) handleInboxList(w http.ResponseWriter, r *http.Request) {
	archived := r.URL.Query().Get("archived") == "true"
	if limit, before, paged, err := parsePageRequest(r); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	} else if paged {
		m.handleArchivePage(w, r, before, limit)
		return
	}
	sources := m.inboxSources()
	remoteCtx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	type result struct {
		source string
		items  []state.InboxItem
		err    error
		paged  bool
	}
	results := make([]result, len(sources))
	// Keep the initial-read capacity available even when archives are paging.
	// The combined fan-out stays bounded without a barrier between the reads.
	probes := make(chan struct{}, fanoutLimit)
	pages := make(chan struct{}, fanoutLimit)
	var wg sync.WaitGroup
	remote := m.remotes()
	for i, source := range sources {
		wg.Go(func() {
			ctx := remoteCtx
			if source == "local" {
				ctx = r.Context()
			}
			if !acquireInboxSlot(ctx, probes) {
				results[i] = result{source: source, err: ctx.Err()}
				return
			}
			var stop context.CancelFunc = func() {}
			if source != "local" {
				ctx, stop = context.WithTimeout(ctx, remoteTimeout)
			}
			var items []state.InboxItem
			var err error
			if remote == nil {
				items, err = m.inboxItems(ctx, source, archived)
			} else {
				items, err = remote.ProbeInboxItems(ctx, source, archived)
			}
			if err == nil {
				items = m.inboxSessionContext(ctx, source, items)
			}
			stop()
			<-probes
			if remote == nil || source == "local" || status.Code(err) != codes.ResourceExhausted {
				results[i] = result{source: source, items: items, err: err}
				return
			}
			if !acquireInboxSlot(remoteCtx, pages) {
				results[i] = result{source: source, err: remoteCtx.Err(), paged: true}
				return
			}
			defer func() { <-pages }()
			items, err = remote.PageInboxItems(remoteCtx, source, archived)
			if err == nil {
				items = m.inboxSessionContext(remoteCtx, source, items)
			}
			results[i] = result{source: source, items: items, err: err, paged: true}
		})
	}
	wg.Wait()
	items := []ItemView{}
	pinned, err := m.Store.PinnedInboxItems(r.Context())
	if err != nil {
		httpx.ServerError(w, "listing pinned Inbox items", err)
		return
	}
	for _, result := range results {
		if result.err != nil {
			if result.source == "local" {
				httpx.ServerError(w, "listing Inbox items", result.err)
				return
			}
			st, ok := status.FromError(result.err)
			if !ok {
				st = status.FromContextError(result.err)
			}
			if r.Context().Err() == nil && !errors.Is(result.err, platforms.ErrRemoteOffline) && st.Code() != codes.Canceled {
				log.WithFields(log.Fields{"remote_id": result.source, "archived": archived,
					"code": st.Code(), "paged": result.paged}).Warn("omitting remote from Inbox list")
			}
			continue
		}
		for _, item := range result.items {
			items = append(items, m.itemView(result.source, item, pinned))
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Pinned != items[j].Pinned {
			return items[i].Pinned
		}
		if items[i].PinnedAt != items[j].PinnedAt {
			return items[i].PinnedAt > items[j].PinnedAt
		}
		return newerItem(items[i], items[j])
	})
	response := map[string]any{"items": items, "unreadTotal": 0} // Deprecated numeric field.
	if m.InstanceID != nil {
		response["localInstanceId"] = m.InstanceID()
	}
	httpx.WriteConditionalJSON(w, r, response)
}

func (m *Module) itemView(source string, item state.InboxItem, pinned map[state.InboxKey]int64) ItemView {
	if item.Category == state.InboxFactory && strings.HasPrefix(item.ID, "factory-action-") {
		if body, found := stripFactoryActionFooter(item.Body); found {
			item.Body = body + "\n\nHistorical Factory action. The external plugin cannot resolve this action."
			if source != "local" {
				item.Body = body + "\n\nIf the owning machine still runs the built-in Factory, open Factory there to resolve this action. Otherwise, this message is historical."
			}
		}
	}
	if item.Category == "" {
		item.Category = state.InboxGeneral
	}
	if item.Permission != nil && source != "local" {
		permission := *item.Permission
		permission.Platform = platforms.CompoundPlatformID(source, permission.Platform)
		item.Permission = &permission
	}
	pinnedAt := pinned[state.InboxKey{RemoteID: source, ItemID: item.ID}]
	return ItemView{item.ID, item.Title, item.Body, item.CreatedAt, item.ReadAt, item.ArchivedAt, source, item.Category, item.Permission, item.Session, pinnedAt > 0, pinnedAt}
}

// A generated action link is the final paragraph and contains only an Epic ID.
func stripFactoryActionFooter(body string) (string, bool) {
	const prefix = "\n\n[Open Factory actions](/factory/epics/"
	start := strings.LastIndex(body, prefix)
	if start < 0 {
		return body, false
	}
	id, closed := strings.CutSuffix(body[start+len(prefix):], ")")
	if !closed || id == "" || strings.ContainsAny(id, " /()\r\n\t") {
		return body, false
	}
	return body[:start], true
}

func acquireInboxSlot(ctx context.Context, sem chan struct{}) bool {
	select {
	case <-ctx.Done():
		return false
	case sem <- struct{}{}:
		return true
	}
}

func (m *Module) handleInboxPin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID       string `json:"id"`
		RemoteID string `json:"remoteId"`
		Pinned   bool   `json:"pinned"`
	}
	if !httpx.ReadJSON(w, r, httpx.MaxRequestBody, &req) {
		return
	}
	if req.ID == "" || req.RemoteID == "" {
		http.Error(w, "id and remoteId are required", http.StatusBadRequest)
		return
	}
	if !m.inboxOwnerAvailable(req.RemoteID) {
		writeInboxOwnerError(w, req.RemoteID)
		return
	}
	var err error
	if req.Pinned {
		err = m.Store.PinInboxItem(r.Context(), req.RemoteID, req.ID)
	} else {
		err = m.Store.UnpinInboxItem(r.Context(), req.RemoteID, req.ID)
	}
	if err != nil {
		httpx.ServerError(w, "updating pinned Inbox item state", err)
		return
	}
	m.changed()
	w.WriteHeader(http.StatusNoContent)
}

func (m *Module) handleInboxRead(w http.ResponseWriter, r *http.Request) {
	var req inboxMutationRequest
	if !httpx.ReadJSON(w, r, httpx.MaxRequestBody, &req) {
		return
	}
	if req.ID == "" || req.RemoteID == "" {
		http.Error(w, "id and remoteId are required", http.StatusBadRequest)
		return
	}
	if !m.inboxOwnerAvailable(req.RemoteID) {
		writeInboxOwnerError(w, req.RemoteID)
		return
	}
	var err error
	if r.URL.Path == "/api/inbox/unread" {
		err = m.inboxMarkUnread(r.Context(), req.RemoteID, req.ID)
	} else {
		err = m.inboxMarkRead(r.Context(), req.RemoteID, req.ID)
	}
	if err != nil {
		httpx.ServerError(w, "updating Inbox item read state", err)
		return
	}
	m.changed()
	w.WriteHeader(http.StatusNoContent)
}

func (m *Module) handleInboxArchive(w http.ResponseWriter, r *http.Request) {
	var req inboxMutationRequest
	if !httpx.ReadJSON(w, r, httpx.MaxRequestBody, &req) {
		return
	}
	refs := append([]inboxRef{}, req.Items...)
	if len(refs) == 0 && req.ID != "" {
		refs = []inboxRef{{req.ID, req.RemoteID}}
	}
	if len(refs) == 0 {
		for _, id := range req.IDs {
			refs = append(refs, inboxRef{id, req.RemoteID})
		}
	}
	if len(refs) == 0 {
		http.Error(w, "items are required", http.StatusBadRequest)
		return
	}
	groups := map[string][]string{}
	seen := map[string]bool{}
	for _, ref := range refs {
		if ref.ID == "" || ref.RemoteID == "" {
			http.Error(w, "each item requires id and remoteId", http.StatusBadRequest)
			return
		}
		key := ref.RemoteID + "\x00" + ref.ID
		if !seen[key] {
			seen[key] = true
			groups[ref.RemoteID] = append(groups[ref.RemoteID], ref.ID)
		}
	}
	for source := range groups {
		if !m.inboxOwnerAvailable(source) {
			writeInboxOwnerError(w, source)
			return
		}
	}
	changed := false
	defer func() {
		if changed {
			m.changed()
		}
	}()
	for source, ids := range groups {
		if err := m.inboxArchive(r.Context(), source, ids); err != nil {
			httpx.ServerError(w, "archiving Inbox items", err)
			return
		}
		changed = true
	}
	w.WriteHeader(http.StatusNoContent)
}

func (m *Module) inboxOwnerAvailable(source string) bool {
	for _, candidate := range m.inboxSources() {
		if candidate == source {
			return true
		}
	}
	return false
}
func (m *Module) inboxMarkRead(ctx context.Context, source, id string) error {
	if r := m.remotes(); r != nil {
		return r.MarkInboxItemRead(ctx, source, id)
	}
	return m.Store.MarkInboxItemRead(ctx, id)
}
func (m *Module) inboxMarkUnread(ctx context.Context, source, id string) error {
	if r := m.remotes(); r != nil {
		return r.MarkInboxItemUnread(ctx, source, id)
	}
	return m.Store.MarkInboxItemUnread(ctx, id)
}
func (m *Module) inboxArchive(ctx context.Context, source string, ids []string) error {
	if r := m.remotes(); r != nil {
		return r.ArchiveInboxItems(ctx, source, ids)
	}
	return m.Store.ArchiveInboxItems(ctx, ids)
}
func writeInboxOwnerError(w http.ResponseWriter, source string) {
	httpx.WriteJSONStatus(w, http.StatusServiceUnavailable, map[string]any{"error": map[string]string{"code": "remote_not_connected", "remoteId": source, "message": "remote " + source + " is not connected"}})
}
