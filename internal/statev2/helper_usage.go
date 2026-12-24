package statev2

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/ocman/ocman/internal/analyticsdata"
)

// HelperUsage is the accounting of one finished temporary helper session. It
// carries no prompt or answer.
type HelperUsage struct {
	ID          string // unique helper run, in canonical session ID form
	SessionID   string // conversation that asked, which the usage belongs to
	Directory   string
	StartedAt   int64
	CompletedAt int64
	Models      []HelperModelUsage
}

type HelperModelUsage struct {
	Provider, Model                                 string
	Cost                                            float64
	Input, Output, Reasoning, CacheRead, CacheWrite int64
}

// HelperInstanceID is the owner's source instance for helper usage. It is not a
// native source: no ingestion sweep, session list or adapter read covers it, so
// only readers that ask for it by ID see helper usage.
func HelperInstanceID(owner string) string {
	return SourceInstanceID(owner, analyticsdata.HelperPlatform, "usage")
}

// RecordHelperUsage stores a content-free row, so analytics counts tokens and
// cost of a helper whose native session was already deleted. It has no finish
// reason: how a helper ended says nothing about the conversation's reliability.
func (d *DB) RecordHelperUsage(ctx context.Context, owner string, u HelperUsage) error {
	if owner == "" || u.ID == "" || u.SessionID == "" {
		return fmt.Errorf("statev2: helper usage needs an owner, an ID and a session")
	}
	if len(u.Models) == 0 {
		return nil
	}
	instance := Instance{ID: HelperInstanceID(owner), OwnerID: owner, Platform: analyticsdata.HelperPlatform, SourceKey: "usage"}
	if err := d.RegisterInstance(ctx, instance); err != nil {
		return err
	}
	batch := Batch{Session: Session{Key: Key{InstanceID: instance.ID, SessionID: u.ID}, ParentID: u.SessionID, Directory: u.Directory,
		CreatedAt: u.StartedAt, UpdatedAt: u.CompletedAt, ReadFormat: ConversationReadFormat, Subagent: true}}
	for i, m := range u.Models {
		metadata, err := json.Marshal(map[string]any{
			"role": "assistant", "providerID": m.Provider, "modelID": m.Model, "cost": m.Cost,
			"time": map[string]int64{"created": u.StartedAt, "completed": u.CompletedAt},
			"tokens": map[string]any{"input": m.Input, "output": m.Output, "reasoning": m.Reasoning,
				"cache": map[string]int64{"read": m.CacheRead, "write": m.CacheWrite}},
		})
		if err != nil {
			return err
		}
		batch.Messages = append(batch.Messages, Message{ID: fmt.Sprintf("%s-%d", u.ID, i), Position: int64(i), Role: "assistant",
			Provider: m.Provider, Model: m.Model, CreatedAt: u.StartedAt, CompletedAt: u.CompletedAt, Cost: m.Cost,
			TokensInput: m.Input, TokensOutput: m.Output, TokensReasoning: m.Reasoning,
			TokensCacheRead: m.CacheRead, TokensCacheWrite: m.CacheWrite, Extensions: metadata})
	}
	_, err := d.Commit(ctx, batch)
	return err
}

// HelperUsageSession returns the conversation a helper row belongs to.
func (d *DB) HelperUsageSession(ctx context.Context, owner, helperID string) (string, error) {
	state, err := d.SessionState(ctx, Key{InstanceID: HelperInstanceID(owner), SessionID: helperID})
	if err != nil {
		return "", err
	}
	if state.Revision == 0 {
		return "", ErrNotFound
	}
	return state.ParentID, nil
}
