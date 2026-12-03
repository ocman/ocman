package sharing

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/ocman/ocman/internal/share"
	"github.com/ocman/ocman/internal/state"
)

type sealedShareBatch struct {
	Chunks     [][]byte
	TurnCursor string
}

func (m *Module) appendShareTurns(ctx context.Context, link state.ShareLink, allocation share.RelayAllocation, key share.Key, selectTurns func(state.ShareLink) (relayChunk, string, error)) error {
	staged, err := m.Store.PendingShareAppend(ctx, link.Token)
	if err != nil {
		return err
	}
	client := share.NewRelayClient(link.RelayURL)
	var batch sealedShareBatch
	if staged != nil {
		if err := json.Unmarshal(staged, &batch); err != nil {
			return err
		}
		if err := m.sendShareBatch(ctx, link, client, allocation, batch); err != nil {
			return err
		}
		link.RelayLastSeq += int64(len(batch.Chunks))
		link.RelayTurnCursor = batch.TurnCursor
	}
	turn, cursor, err := selectTurns(link)
	if err != nil || turn.Session == nil {
		return err
	}
	if err := client.RefreshLimits(ctx, &allocation); err != nil {
		return err
	}
	chunks, err := splitShareSnapshot(turn.Session, turn.Messages, turn.Parts, shareChunkBudget(allocation.MaxChunkBytes))
	if err != nil {
		return err
	}
	first := uint64(link.RelayLastSeq + 1)
	if allocation.MaxChunks > 0 && first+uint64(len(chunks)) > uint64(allocation.MaxChunks) {
		return share.TooLarge("share has too many chunks")
	}
	batch = sealedShareBatch{Chunks: make([][]byte, len(chunks)), TurnCursor: cursor}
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

func (m *Module) sendShareBatch(ctx context.Context, link state.ShareLink, client share.RelayClient, allocation share.RelayAllocation, batch sealedShareBatch) error {
	last := link.RelayLastSeq + int64(len(batch.Chunks))
	for i, ciphertext := range batch.Chunks {
		if err := client.Put(ctx, allocation, uint64(link.RelayLastSeq+1+int64(i)), ciphertext); err != nil {
			if share.ChunkSizeRejected(err) {
				// Retire the entire reserved range, including any prefix that did
				// reach the relay. The next notification reselects from the old
				// turn cursor; no ciphertext is ever replaced at an old sequence.
				return errors.Join(err, m.Store.CommitShareAppend(ctx, link.Token, link.RelayLastSeq, last, link.RelayTurnCursor))
			}
			return err
		}
	}
	return m.Store.CommitShareAppend(ctx, link.Token, link.RelayLastSeq, last, batch.TurnCursor)
}
