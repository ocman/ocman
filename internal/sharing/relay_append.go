package sharing

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/ocman/ocman/internal/share"
	"github.com/ocman/ocman/internal/state"
)

// minShareChunkBytes is the smallest relay chunk limit the publisher adapts
// to: the minimum chunk budget plus the sealing margin.
const minShareChunkBytes = 16<<10 + shareChunkSafetyMargin

type sealedShareBatch struct {
	Chunks       [][]byte
	TurnCursor   string
	TurnCursorAt int64
}

// turnSelector returns the turns to append after the link's cursor, and the
// cursor to record once they are stored. An empty chunk means nothing to do.
type turnSelector func(state.ShareLink) (relayChunk, string, int64)

func shareChunkLimit(link state.ShareLink) int64 {
	if link.RelayMaxChunkBytes > 0 {
		return link.RelayMaxChunkBytes
	}
	return 1 << 20
}

// appendShareTurns publishes the selected turns. When the relay rejects a
// chunk as too large, it retries the same turns at fresh sequences with a
// halved chunk limit, clamped to the supported minimum, until they fit or
// the limit cannot shrink further.
func (m *Module) appendShareTurns(ctx context.Context, link state.ShareLink, key share.Key, selectTurns turnSelector) error {
	client := share.NewRelayClient(link.RelayURL)
	for {
		limit := shareChunkLimit(link)
		err := m.appendShareBatch(ctx, &link, client, key, selectTurns)
		if !share.ChunkSizeRejected(err) || shareChunkLimit(link) >= limit {
			return err
		}
	}
}

func (m *Module) appendShareBatch(ctx context.Context, link *state.ShareLink, client share.RelayClient, key share.Key, selectTurns turnSelector) error {
	allocation := share.RelayAllocation{
		ID: link.RelayID, DeleteToken: link.RelayDeleteToken,
		MaxChunkBytes: shareChunkLimit(*link),
	}
	staged, err := m.Store.PendingShareAppend(ctx, link.Token)
	if err != nil {
		return err
	}
	if staged != nil {
		var batch sealedShareBatch
		if err := json.Unmarshal(staged, &batch); err != nil {
			return err
		}
		if err := m.sendShareBatch(ctx, link, client, allocation, batch); err != nil {
			return err
		}
	}
	turn, cursor, cursorAt := selectTurns(*link)
	if turn.Session == nil {
		return nil
	}
	maxChunks, live, err := currentShareLimits(ctx, client, &allocation)
	if err != nil {
		return err
	}
	chunks, err := splitShareSnapshot(turn.Session, turn.Messages, turn.Parts, shareChunkBudget(allocation.MaxChunkBytes))
	if err != nil {
		return err
	}
	// Reject a batch that cannot fit before writing any of it: the viewer
	// would render an uploaded prefix as an incomplete turn.
	// A relay that cannot report its current count only takes single-chunk
	// batches, which are never partly visible.
	first := uint64(link.RelayLastSeq + 1)
	if !live && len(chunks) > 1 {
		return errRelayLimitsUnknown
	}
	if maxChunks > 0 && first+uint64(len(chunks)) > uint64(maxChunks) {
		return share.TooLarge("share has too many chunks")
	}
	batch := sealedShareBatch{Chunks: make([][]byte, len(chunks)), TurnCursor: cursor, TurnCursorAt: cursorAt}
	for i, chunk := range chunks {
		payload, err := json.Marshal(chunk)
		if err != nil {
			return err
		}
		batch.Chunks[i], err = share.Seal(key, link.RelayID, first+uint64(i), payload)
		if err != nil {
			return err
		}
		if int64(len(batch.Chunks[i])) > allocation.MaxChunkBytes {
			return share.TooLarge("chunk is too large after encryption")
		}
	}
	encoded, err := json.Marshal(batch)
	if err != nil {
		return err
	}
	if err := m.Store.StageShareAppend(ctx, link.Token, link.RelayLastSeq, encoded); err != nil {
		return err
	}
	return m.sendShareBatch(ctx, link, client, allocation, batch)
}

// sendShareBatch uploads a staged batch. Uncertain failures leave it staged
// for a byte-identical retry. A definitive size rejection retires its whole
// sequence range, including any prefix that reached the relay, so no
// sequence is ever rewritten with different bytes.
func (m *Module) sendShareBatch(ctx context.Context, link *state.ShareLink, client share.RelayClient, allocation share.RelayAllocation, batch sealedShareBatch) error {
	last := link.RelayLastSeq + int64(len(batch.Chunks))
	for i, ciphertext := range batch.Chunks {
		err := client.Put(ctx, allocation, uint64(link.RelayLastSeq+1+int64(i)), ciphertext)
		if err == nil {
			continue
		}
		if !share.ChunkSizeRejected(err) {
			return err
		}
		limit := max(allocation.MaxChunkBytes/2, min(allocation.MaxChunkBytes, minShareChunkBytes))
		if rerr := m.Store.RetireShareAppend(ctx, link.Token, link.RelayLastSeq, last, limit); rerr != nil {
			return errors.Join(err, rerr)
		}
		link.RelayLastSeq, link.RelayMaxChunkBytes = last, limit
		return err
	}
	if err := m.Store.CommitShareAppend(ctx, link.Token, link.RelayLastSeq, last, batch.TurnCursor, batch.TurnCursorAt); err != nil {
		return err
	}
	link.RelayLastSeq, link.RelayTurnCursor, link.RelayTurnCursorAt = last, batch.TurnCursor, batch.TurnCursorAt
	return nil
}

// errRelayLimitsUnknown rejects a multi-chunk batch for a relay without the
// limits endpoint: its chunk-count limit may have changed since the share was
// created, so a batch could fail after its first chunks became visible.
var errRelayLimitsUnknown = errors.New("share relay does not report its current limits; update the relay to publish turns that need several chunks")

// currentShareLimits applies the relay's current limits. The chunk size only
// ever shrinks below the stored limit, so a relay that reports more than it
// accepts cannot undo a learned reduction. live is false for relays without
// the limits endpoint.
func currentShareLimits(ctx context.Context, client share.RelayClient, allocation *share.RelayAllocation) (maxChunks int, live bool, err error) {
	limits, ok, err := client.Limits(ctx)
	if err != nil || !ok {
		return 0, false, err
	}
	if limits.MaxChunkBytes > 0 && limits.MaxChunkBytes < allocation.MaxChunkBytes {
		allocation.MaxChunkBytes = limits.MaxChunkBytes
	}
	return limits.MaxChunks, true, nil
}
