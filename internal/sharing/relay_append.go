package sharing

import (
	"context"
	"encoding/json"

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
	chunks, err := splitShareSnapshot(turn.Session, turn.Messages, turn.Parts, shareChunkBudget(0))
	if err != nil {
		return err
	}
	first := uint64(link.RelayLastSeq + 1)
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
	for i, ciphertext := range batch.Chunks {
		if err := client.Put(ctx, allocation, uint64(link.RelayLastSeq+1+int64(i)), ciphertext); err != nil {
			return err
		}
	}
	return m.Store.CommitShareAppend(ctx, link.Token, link.RelayLastSeq, link.RelayLastSeq+int64(len(batch.Chunks)), batch.TurnCursor)
}
