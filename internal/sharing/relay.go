package sharing

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/share"
	"github.com/ocman/ocman/internal/state"
)

type relayChunk struct {
	Session  *db.Session       `json:"session,omitempty"`
	Messages []db.Message      `json:"messages"`
	Parts    []db.Part         `json:"parts"`
	ReadOnly bool              `json:"readOnly"`
	View     *conversationView `json:"view,omitempty"`
}

// conversationView records display preferences, not content restrictions.
type conversationView struct {
	ShowToolDetails       *bool `json:"showToolDetails,omitempty"`
	CompactToolCalls      *bool `json:"compactToolCalls,omitempty"`
	CollapseAgentActivity *bool `json:"collapseAgentActivity,omitempty"`
	ShowReasoning         *bool `json:"showReasoning,omitempty"`
	ShowMessageMetadata   *bool `json:"showMessageMetadata,omitempty"`
}

// createRelayShare allocates a blind relay record and uploads a complete
// encrypted snapshot as chunk zero. If any step fails the local share is
// left local-only rather than returning a dead cross-machine URL.
func (m *Module) createRelayShare(ctx context.Context, link state.ShareLink, adapter platforms.Platform, view *conversationView) (state.ShareLink, error) {
	if m.RelayURL() == "" {
		return link, nil
	}
	unlock := m.lockShareSession(link.Platform, link.SessionID)
	defer unlock()
	client := share.NewRelayClient(m.RelayURL())
	allocation, err := client.Create(ctx)
	if err != nil {
		return link, err
	}
	key := share.NewKey()
	detail, err := snapshotShareDetail(ctx, adapter, link.SessionID)
	if err != nil {
		_ = client.Delete(ctx, allocation)
		return link, err
	}
	chunks, err := splitShareSnapshot(relayChunk{
		Session: detail.Session, Messages: detail.Messages,
		Parts: truncateShareParts(detail.Parts, sharePartTextLimit), View: view,
	}, shareChunkBudget(allocation.MaxChunkBytes))
	if err != nil {
		_ = client.Delete(ctx, allocation)
		return link, err
	}
	lastSeq, err := m.uploadChunks(ctx, client, allocation, key, 0, chunks)
	if err != nil {
		_ = client.Delete(ctx, allocation)
		return link, err
	}
	cursor, cursorAt := lastCompletedReply(detail.Messages)
	relay := state.ShareRelay{
		URL: m.RelayURL(), ID: allocation.ID, Key: key.String(), DeleteToken: allocation.DeleteToken, LastSeq: lastSeq,
		TurnCursor: cursor, TurnCursorAt: cursorAt, MaxChunkBytes: allocation.MaxChunkBytes,
	}
	if err := m.Store.SetShareRelay(ctx, link.Token, relay); err != nil {
		_ = client.Delete(ctx, allocation)
		return link, err
	}
	link.RelayURL = m.RelayURL()
	link.RelayID = allocation.ID
	link.RelayKey = key.String()
	link.RelayDeleteToken = allocation.DeleteToken
	link.RelayLastSeq = lastSeq
	link.RelayFollowsTurns = true
	link.RelayTurnCursor, link.RelayTurnCursorAt = cursor, cursorAt
	link.RelayMaxChunkBytes = allocation.MaxChunkBytes
	return link, nil
}

// uploadChunks seals and uploads chunks starting at firstSeq, returning
// the last sequence number written.
func (m *Module) uploadChunks(
	ctx context.Context,
	client share.RelayClient,
	allocation share.RelayAllocation,
	key share.Key,
	firstSeq uint64,
	chunks []relayChunk,
) (int64, error) {
	if allocation.MaxChunks > 0 && (firstSeq >= uint64(allocation.MaxChunks) || len(chunks) > allocation.MaxChunks-int(firstSeq)) {
		return int64(firstSeq) - 1, share.TooLarge("share has too many chunks")
	}

	lastSeq := int64(firstSeq) - 1
	upload := share.ChunkUploader{Client: client, Alloc: allocation, Key: key}
	for i, chunk := range chunks {
		payload, err := json.Marshal(chunk)
		if err != nil {
			return lastSeq, fmt.Errorf("encoding relay chunk: %w", err)
		}
		seq := firstSeq + uint64(i)
		if err := upload.Put(ctx, seq, payload); err != nil {
			return lastSeq, err
		}
		lastSeq = int64(seq)
	}
	return lastSeq, nil
}

// PublishCompletedTurn appends every completed turn after each link's cursor.
// Links shared before turn tracking receive no further updates.
func (m *Module) PublishCompletedTurn(ctx context.Context, adapter platforms.Platform, sessionID string) error {
	platform := string(adapter.ID())
	unlock := m.lockShareSession(platform, sessionID)
	defer unlock()
	links, err := m.Store.ListActiveShareLinks(ctx, platform, sessionID)
	if err != nil {
		return err
	}
	if len(links) == 0 {
		// Unshared sessions need no transcript, including deleted helpers.
		return nil
	}
	detail, err := refreshedShareDetail(ctx, adapter, sessionID)
	if err != nil {
		return err
	}
	for _, link := range links {
		if link.RelayID == "" {
			continue
		}
		if !link.RelayFollowsTurns {
			continue
		}
		key, err := share.ParseKey(link.RelayKey)
		if err != nil {
			return err
		}
		if err := m.appendShareTurns(ctx, link, key, shareTurnSelector(detail, link)); err != nil {
			return err
		}
	}
	return nil
}

func (m *Module) lockShareSession(platform, sessionID string) func() {
	h := fnv.New32a()
	_, _ = h.Write([]byte(platform + "\x00" + sessionID))
	mu := &m.appendLocks[h.Sum32()%uint32(len(m.appendLocks))]
	mu.Lock()
	return mu.Unlock
}

// An idle event can arrive before ingestion commits the final streaming answer.
// Wait for a fresh retained read before sealing a permanent relay chunk.
func refreshedShareDetail(ctx context.Context, adapter platforms.Platform, sessionID string) (*platforms.SessionDetail, error) {
	// Remote adapters must refresh on the owner, not against the hub's cache.
	if remote, ok := adapter.(interface {
		FreshSession(context.Context, string, int, int) (*platforms.SessionDetail, error)
	}); ok {
		return remote.FreshSession(ctx, sessionID, exportFetchLimit, 0)
	}
	return snapshotShareDetail(ctx, adapter, sessionID)
}

// For remote snapshots, use the owner's retained history even if the native
// transcript was deleted. Local cache maintainers still refresh as before.
func snapshotShareDetail(ctx context.Context, adapter platforms.Platform, sessionID string) (*platforms.SessionDetail, error) {
	if history, ok := adapter.(platforms.SessionCacheMaintainer); ok {
		if err := history.RefreshSession(ctx, sessionID); err != nil {
			return nil, fmt.Errorf("refreshing shared session history: %w", err)
		}
	}
	return adapter.Session(ctx, sessionID, exportFetchLimit, 0)
}

// shareTurnSelector reads the link's backlog once and serves each batch from
// it. A cursor outside that backlog, such as a staged batch's reply that was
// removed before the batch was retried, reselects from history so the
// removed-cursor fallback applies.
func shareTurnSelector(detail *platforms.SessionDetail, link state.ShareLink) turnSelector {
	start, backlog := link.RelayTurnCursor, shareTurnsAfter(detail, link)
	return func(link state.ShareLink) shareBacklog {
		if link.RelayTurnCursor == start {
			return backlog
		}
		if rest, ok := backlog.after(link.RelayTurnCursor); ok {
			return rest
		}
		start, backlog = link.RelayTurnCursor, shareTurnsAfter(detail, link)
		return backlog
	}
}
