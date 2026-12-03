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

// turnSelector returns the completed turns after the link's cursor.
type turnSelector func(state.ShareLink) shareBacklog

func shareChunkLimit(link state.ShareLink) int64 {
	if link.RelayMaxChunkBytes > 0 {
		return link.RelayMaxChunkBytes
	}
	return 1 << 20
}

// appendShareTurns publishes the turns after the link's cursor. Each batch
// packs as many consecutive turns as fit the relay's remaining capacity, and
// the loop drains the rest. When the relay rejects a chunk as too large, it
// retries the same turns at fresh sequences with a halved chunk limit,
// clamped to the supported minimum, until they fit or the limit cannot
// shrink further.
func (m *Module) appendShareTurns(ctx context.Context, link state.ShareLink, key share.Key, selectTurn turnSelector) error {
	client := share.NewRelayClient(link.RelayURL)
	for {
		limit := shareChunkLimit(link)
		published, err := m.appendShareBatch(ctx, &link, client, key, selectTurn)
		if share.ChunkSizeRejected(err) && shareChunkLimit(link) < limit {
			continue
		}
		if err != nil || !published {
			return err
		}
	}
}

// appendShareBatch finishes a staged batch, or publishes the next turns.
// It reports whether anything was published.
func (m *Module) appendShareBatch(ctx context.Context, link *state.ShareLink, client share.RelayClient, key share.Key, selectTurn turnSelector) (bool, error) {
	allocation := share.RelayAllocation{
		ID: link.RelayID, DeleteToken: link.RelayDeleteToken,
		MaxChunkBytes: shareChunkLimit(*link),
	}
	staged, err := m.Store.PendingShareAppend(ctx, link.Token)
	if err != nil {
		return false, err
	}
	if staged != nil {
		var batch sealedShareBatch
		if err := json.Unmarshal(staged, &batch); err != nil {
			return false, err
		}
		// The relay's limits can change between staging and retry. Keep
		// the staged bytes until the whole range is known to fit. The probe
		// works on a copy: a size rejection of these bytes halves the limit
		// they were sealed under, not the relay's current one.
		probe := allocation
		if err := checkShareBatchFits(ctx, client, *link, &probe, len(batch.Chunks)); err != nil {
			return false, err
		}
		return true, m.sendShareBatch(ctx, link, client, allocation, batch)
	}
	backlog := selectTurn(*link)
	if len(backlog.Turns) == 0 {
		return false, nil
	}
	maxChunks, live, err := currentShareLimits(ctx, client, &allocation)
	if err != nil {
		return false, err
	}
	first := uint64(link.RelayLastSeq + 1)
	chunks, cursor, cursorAt, err := packShareTurns(backlog, shareChunkBudget(allocation.MaxChunkBytes), func(n int) error {
		return shareBatchFits(first, n, maxChunks, live)
	})
	if err != nil {
		return false, err
	}
	batch := sealedShareBatch{Chunks: make([][]byte, len(chunks)), TurnCursor: cursor, TurnCursorAt: cursorAt}
	for i, chunk := range chunks {
		payload, err := json.Marshal(chunk)
		if err != nil {
			return false, err
		}
		batch.Chunks[i], err = share.Seal(key, link.RelayID, first+uint64(i), payload)
		if err != nil {
			return false, err
		}
		if int64(len(batch.Chunks[i])) > allocation.MaxChunkBytes {
			return false, share.TooLarge("chunk is too large after encryption")
		}
	}
	encoded, err := json.Marshal(batch)
	if err != nil {
		return false, err
	}
	if err := m.Store.StageShareAppend(ctx, link.Token, link.RelayLastSeq, encoded); err != nil {
		return false, err
	}
	return true, m.sendShareBatch(ctx, link, client, allocation, batch)
}

// shareBatchFits rejects a batch before any of it is written: the viewer
// would render an uploaded prefix as an incomplete turn. A relay that cannot
// report its current count only takes single-chunk batches.
func shareBatchFits(first uint64, chunks, maxChunks int, live bool) error {
	if !live && chunks > 1 {
		return errRelayLimitsUnknown
	}
	if maxChunks > 0 && first+uint64(chunks) > uint64(maxChunks) {
		return share.TooLarge("share has too many chunks")
	}
	return nil
}

func checkShareBatchFits(ctx context.Context, client share.RelayClient, link state.ShareLink, allocation *share.RelayAllocation, chunks int) error {
	maxChunks, live, err := currentShareLimits(ctx, client, allocation)
	if err != nil {
		return err
	}
	return shareBatchFits(uint64(link.RelayLastSeq+1), chunks, maxChunks, live)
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

// packShareTurns splits the longest run of leading turns whose chunks fit.
// Chunk counts only grow as turns are added, so the search stops at the
// first run that does not fit. If even the first turn does not fit, its
// error is returned.
func packShareTurns(backlog shareBacklog, budget int, fits func(chunks int) error) ([]relayChunk, string, int64, error) {
	split := func(n int) ([]relayChunk, string, int64, error) {
		chunk, cursor, cursorAt := backlog.batch(n)
		chunks, err := splitShareSnapshot(chunk.Session, chunk.Messages, chunk.Parts, budget)
		return chunks, cursor, cursorAt, err
	}
	all, cursor, cursorAt, err := split(len(backlog.Turns))
	if err != nil || fits(len(all)) == nil {
		return all, cursor, cursorAt, err
	}
	var best []relayChunk
	for n := 1; n < len(backlog.Turns); n++ {
		chunks, c, at, err := split(n)
		if err != nil {
			return nil, "", 0, err
		}
		if err := fits(len(chunks)); err != nil {
			if best == nil {
				return nil, "", 0, err
			}
			break
		}
		best, cursor, cursorAt = chunks, c, at
	}
	if best == nil {
		return nil, "", 0, fits(len(all))
	}
	return best, cursor, cursorAt, nil
}
