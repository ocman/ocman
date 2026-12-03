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
	Session  *db.Session  `json:"session,omitempty"`
	Messages []db.Message `json:"messages"`
	Parts    []db.Part    `json:"parts"`
	ReadOnly bool         `json:"readOnly"`
}

// createRelayShare allocates a blind relay record and uploads a complete
// encrypted snapshot as chunk zero. If any step fails the local share is
// left local-only rather than returning a dead cross-machine URL.
func (m *Module) createRelayShare(ctx context.Context, link state.ShareLink, adapter platforms.Platform) (state.ShareLink, error) {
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
	chunks, err := splitShareSnapshot(
		detail.Session,
		detail.Messages,
		truncateShareParts(detail.Parts, sharePartTextLimit),
		shareChunkBudget(allocation.MaxChunkBytes),
	)
	if err != nil {
		_ = client.Delete(ctx, allocation)
		return link, err
	}
	lastSeq, err := m.uploadChunks(ctx, client, allocation, key, 0, chunks)
	if err != nil {
		_ = client.Delete(ctx, allocation)
		return link, err
	}
	cursor := ""
	if owner, _ := platforms.SplitPlatformID(link.Platform); owner != "" {
		for i := len(detail.Messages) - 1; i >= 0; i-- {
			message := detail.Messages[i]
			var data shareMessageData
			if json.Unmarshal(message.Data, &data) != nil {
				continue
			}
			if _, ok := completedShareReply(message, data); ok {
				cursor = detail.Messages[i].ID
				break
			}
		}
	}
	if err := m.Store.SetShareRelay(ctx, link.Token, m.RelayURL(), allocation.ID, key.String(), allocation.DeleteToken, lastSeq, cursor); err != nil {
		_ = client.Delete(ctx, allocation)
		return link, err
	}
	link.RelayURL = m.RelayURL()
	link.RelayID = allocation.ID
	link.RelayKey = key.String()
	link.RelayDeleteToken = allocation.DeleteToken
	link.RelayLastSeq = lastSeq
	link.RelayTurnCursor = cursor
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

// PublishCompletedTurn reconciles remote shares against retained completed
// turns. Local shares keep their existing latest-turn behavior.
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
	turn := latestCompletedTurn(detail.Session, detail.Messages, truncateShareParts(detail.Parts, sharePartTextLimit))
	owner, _ := platforms.SplitPlatformID(platform)

	for _, link := range links {
		if link.RelayID == "" {
			continue
		}
		key, err := share.ParseKey(link.RelayKey)
		if err != nil {
			return err
		}
		allocation := share.RelayAllocation{
			ID: link.RelayID, DeleteToken: link.RelayDeleteToken,
			// Existing shares predate negotiated limits; retain the relay
			// defaults as a safe fallback until they are recreated.
			MaxChunkBytes: 1 << 20,
		}
		if err := m.appendShareTurns(ctx, link, allocation, key, func(link state.ShareLink) (relayChunk, string, error) {
			if owner != "" {
				return remoteShareTurns(detail, link)
			}
			return turn, "", nil
		}); err != nil {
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

func latestCompletedTurn(session *db.Session, messages []db.Message, parts []db.Part) relayChunk {
	if len(messages) == 0 {
		return relayChunk{Session: session, Messages: []db.Message{}, Parts: []db.Part{}, ReadOnly: true}
	}
	start := len(messages) - 1
	for start > 0 {
		var data db.MessageData
		if json.Unmarshal(messages[start].Data, &data) == nil && data.Role == "user" {
			break
		}
		start--
	}
	selected := messages[start:]
	ids := make(map[string]bool, len(selected))
	for _, message := range selected {
		ids[message.ID] = true
	}
	selectedParts := make([]db.Part, 0)
	for _, part := range parts {
		if ids[part.MessageID] {
			selectedParts = append(selectedParts, part)
		}
	}
	return relayChunk{Session: session, Messages: selected, Parts: selectedParts, ReadOnly: true}
}
