package codexprovider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/db"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	codexappserver "github.com/ocman/ocman/internal/platforms/codex/appserver"
	log "github.com/sirupsen/logrus"
)

// acpSeedTimeout bounds how long a turn waits for native history to report its
// user message before the turn fails.
const acpSeedTimeout = 5 * time.Second

type acpItem struct {
	native        codexappserver.Item
	tool          acp.SessionUpdateToolCall
	textBuf       strings.Builder
	summaryBuf    strings.Builder
	startedAt     int64
	completedAt   int64
	infoPublished bool
}

func (a *acpExecution) update(_ context.Context, p acp.SessionNotification) error {
	id := string(p.SessionId)
	if usage := p.Update.UsageUpdate; usage != nil {
		return acpexec.PublishUsage(id, usage, a.b.sup.Publish)
	}
	if suggestions := p.Update.PromptSuggestionsUpdate; suggestions != nil {
		if a.b.opts.MCP.PromptSuggestions() {
			acpexec.PublishPromptSuggestion(id, suggestions, a.b.sup.Publish)
		}
		return nil
	}
	if commands := p.Update.AvailableCommandsUpdate; commands != nil {
		a.observeCommands(id, commands.AvailableCommands)
		return nil
	}
	if a.heldBack(p) {
		return nil
	}
	return a.apply(p)
}

// apply records an update in the session's current turn.
func (a *acpExecution) apply(p acp.SessionNotification) error {
	id := string(p.SessionId)
	if status := threadStatus(p.Update); status != "" {
		a.observeStatus(id, status, p)
		return nil
	}
	a.mu.Lock()
	turn := a.turns[id]
	a.mu.Unlock()
	if turn == nil {
		return nil // catalog/config updates outside an admitted turn
	}
	turn.mu.Lock()
	defer turn.mu.Unlock()
	u := p.Update
	var itemID string
	if text, msgID, thought, ok := acpexec.TextChunk(u); ok {
		itemID = a.chunk(turn, text, msgID, thought)
	} else {
		switch {
		case u.ToolCall != nil:
			itemID = string(u.ToolCall.ToolCallId)
			startedAt := now()
			entry := &acpItem{tool: *u.ToolCall, startedAt: startedAt}
			entry.native = acpToolItem(*u.ToolCall, entry)
			turn.items[itemID] = entry
		case u.ToolCallUpdate != nil:
			itemID = string(u.ToolCallUpdate.ToolCallId)
			entry := turn.items[itemID]
			if entry == nil {
				// The start may predate this turn's admission. Synthesize the item;
				// native reconciliation publishes the authoritative tool at settlement.
				log.WithFields(log.Fields{"native_session_id": id, "tool": itemID}).Warn("Codex ACP updated an unseen tool call")
				entry = &acpItem{tool: acp.SessionUpdateToolCall{ToolCallId: u.ToolCallUpdate.ToolCallId}, startedAt: now()}
				turn.items[itemID] = entry
			}
			acpexec.MergeToolCallUpdate(&entry.tool, u.ToolCallUpdate)
			entry.native = acpToolItem(entry.tool, entry)
		default:
			return nil
		}
	}
	if itemID == "" {
		return nil
	}
	if !turn.userSeeded && !turn.command {
		// Never poll native history here: the SDK delivers every session's
		// notifications on this goroutine. Publish once the user is seeded.
		if !slices.Contains(turn.buffered, itemID) {
			turn.buffered = append(turn.buffered, itemID)
		}
		if turn.seedDone == nil {
			a.startSeed(id, turn)
		}
		return nil
	}
	return a.publishItem(id, turn, itemID)
}

// publishItem requires turn.mu.
func (a *acpExecution) publishItem(id string, turn *acpTurn, itemID string) error {
	entry := turn.items[itemID]
	turn.conv.AddItem(entry.native, turn.started)
	info, parts := turn.conv.Live(itemID)
	if entry.infoPublished {
		info = nil
	} else if info != nil {
		entry.infoPublished = true
	}
	return a.b.publishMessage(id, info, parts)
}

func (a *acpExecution) chunk(turn *acpTurn, text string, messageID *string, thought bool) string {
	if messageID == nil || *messageID == "" {
		// The adapter also emits notices without a native message identity.
		// Keep them in diagnostics, not as unconfirmable conversation messages.
		log.WithField("notice", text).Warn("Codex ACP notice")
		return ""
	}
	id := *messageID
	entry := turn.items[id]
	if entry == nil {
		kind := codexappserver.ItemAgentMessage
		if thought {
			kind = codexappserver.ItemReasoning
		}
		// The turn starts before Codex records the user message. Timestamp the
		// first chunk when it arrives so the reply sorts after that prompt.
		entry = &acpItem{native: codexappserver.Item{ID: id, Type: kind, StartedAtMs: now()}}
		turn.items[id] = entry
	}
	if thought {
		entry.summaryBuf.WriteString(text)
		if len(entry.native.Summary) == 0 {
			entry.native.Summary = []string{entry.summaryBuf.String()}
		} else {
			entry.native.Summary[0] = entry.summaryBuf.String()
		}
	} else {
		entry.textBuf.WriteString(text)
		entry.native.Text = entry.textBuf.String()
	}
	return id
}

func acpToolItem(tool acp.SessionUpdateToolCall, entry *acpItem) codexappserver.Item {
	it := codexappserver.Item{ID: string(tool.ToolCallId), Type: codexappserver.ItemDynamicToolCall,
		Tool: tool.Title, Status: "inProgress", StartedAtMs: entry.startedAt}
	it.Arguments, _ = json.Marshal(tool.RawInput)
	input := arguments(it.Arguments)
	if command, ok := input["command"].(string); ok {
		it.Type, it.Command = codexappserver.ItemCommandExecution, command
	}
	var output []string
	for _, content := range tool.Content {
		if content.Content != nil && content.Content.Content.Text != nil {
			output = append(output, content.Content.Content.Text.Text)
		}
	}
	text := strings.Join(output, "\n")
	var rawText *string
	if json.Unmarshal(tool.RawOutput, &rawText) == nil && rawText != nil {
		text = *rawText
	}
	it.AggregatedOutput = &text
	it.Result, _ = json.Marshal(map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}})
	switch tool.Status {
	case acp.ToolCallStatusCompleted:
		if entry.completedAt == 0 {
			entry.completedAt = now()
		}
		it.Status, it.CompletedAtMs = "completed", entry.completedAt
	case acp.ToolCallStatusFailed:
		if entry.completedAt == 0 {
			entry.completedAt = now()
		}
		it.Status, it.CompletedAtMs = "failed", entry.completedAt
	}
	return it
}

// startSeed requires turn.mu. The seeding goroutine is bounded by
// acpSeedTimeout and cancelled when the turn's prompt settles.
func (a *acpExecution) startSeed(id string, turn *acpTurn) {
	ctx, cancel := context.WithTimeout(a.b.ctx, acpSeedTimeout)
	done := make(chan struct{})
	turn.seedDone, turn.seedCancel = done, cancel
	go func() {
		defer close(done)
		defer cancel()
		if err := a.seedUser(ctx, id, turn); err != nil && !errors.Is(err, context.Canceled) {
			a.failTurn(id, turn, err)
		}
	}()
}

// awaitSeed lets user seeding finish before settlement, or stops it when the
// turn ended without a reply to group.
func (a *acpExecution) awaitSeed(turn *acpTurn, stop bool) {
	turn.mu.Lock()
	done, cancel := turn.seedDone, turn.seedCancel
	turn.mu.Unlock()
	if done == nil {
		return
	}
	if stop {
		cancel()
	}
	<-done
}

// failTurn fails one session's turn without disconnecting the shared adapter.
func (a *acpExecution) failTurn(id string, turn *acpTurn, err error) {
	turn.mu.Lock()
	if turn.err == nil {
		turn.err = err
	}
	turn.mu.Unlock()
	a.mu.Lock()
	c, current := a.client, a.turns[id] == turn
	a.mu.Unlock()
	if c == nil || !current {
		return
	}
	ctx, cancel := context.WithTimeout(a.b.ctx, rpcTimeout)
	defer cancel()
	if err := c.Cancel(ctx, acp.SessionId(id)); err != nil {
		log.WithError(err).WithField("native_session_id", id).Warn("cancelling failed Codex ACP turn")
	}
}

// seedUser polls native history without holding turn.mu, then seeds the user
// and publishes the items buffered while it waited.
func (a *acpExecution) seedUser(ctx context.Context, id string, turn *acpTurn) error {
	native, _, err := a.b.conn(ctx)
	if err != nil {
		return err
	}
	for {
		entries, err := native.ListItems(ctx, id)
		if err != nil && !acpHistoryPending(err) {
			return err
		}
		index := -1
		for i, entry := range entries {
			if entry.Item.Type == codexappserver.ItemUserMessage {
				index = i
			}
		}
		if index >= 0 && entries[index].Item.ID != turn.baseUser {
			turn.mu.Lock()
			defer turn.mu.Unlock()
			turn.nativeID = entries[index].TurnID
			user := entries[index].Item
			if user.StartedAtMs == 0 {
				user.StartedAtMs = entries[index].StartedAtMs
			}
			turn.conv.AddItem(user, turn.started)
			info, parts := turn.conv.Live(user.ID)
			if err := a.b.publishMessage(id, info, parts); err != nil {
				return err
			}
			// Native conversion groups the reply under its first item, even an
			// empty reasoning item ACP never reports. Seed preceding items so
			// streamed and historical assistant message IDs stay identical.
			for _, entry := range entries[index+1:] {
				if turn.items[entry.Item.ID] != nil {
					break
				}
				item := entry.Item
				if item.StartedAtMs == 0 {
					item.StartedAtMs = entry.StartedAtMs
				}
				if item.CompletedAtMs == 0 {
					item.CompletedAtMs = entry.CompletedAtMs
				}
				turn.conv.AddItem(item, turn.started)
				info, parts = turn.conv.Live(entry.Item.ID)
				if err := a.b.publishMessage(id, info, parts); err != nil {
					return err
				}
			}
			turn.userSeeded = true
			buffered := turn.buffered
			turn.buffered = nil
			var failed error
			for _, itemID := range buffered {
				if err := a.publishItem(id, turn, itemID); err != nil && failed == nil {
					failed = err
				}
			}
			return failed
		}
		timer := time.NewTimer(25 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("codex ACP user identity unavailable: %w", ctx.Err())
		case <-timer.C:
		}
	}
}

// reconcile publishes the authoritative native turn before idle, including its
// original item IDs, full tool payloads and rollout-derived token accounting.
func (a *acpExecution) reconcile(parent context.Context, id string, turn *acpTurn, cancelled bool) error {
	ctx, cancel := context.WithTimeout(parent, rpcTimeout)
	defer cancel()
	native, _, err := a.b.conn(ctx)
	if err != nil {
		return err
	}
	last, err := acpFinalTurn(ctx, native, id, turn, cancelled)
	if err != nil {
		return err
	}
	if last == nil {
		return nil
	}
	if turn.nativeID != "" && last.ID != turn.nativeID {
		return errors.New("codex ACP native turn identity changed before settlement")
	}
	entries, err := native.ListItems(ctx, id)
	if err != nil {
		return err
	}
	last.Items = nil
	for _, entry := range entries {
		if entry.TurnID == last.ID {
			it := entry.Item
			if it.StartedAtMs == 0 {
				it.StartedAtMs = entry.StartedAtMs
			}
			if it.CompletedAtMs == 0 {
				it.CompletedAtMs = entry.CompletedAtMs
			}
			last.Items = append(last.Items, it)
		}
	}
	conv := &Converter{SessionID: id, ProviderID: turn.conv.ProviderID, ModelID: turn.conv.ModelID}
	if thread, err := native.ReadThread(ctx, id, false); err == nil {
		conv.defaults(thread)
		usage, uerr := a.usage.read(thread.Path)
		if errors.Is(uerr, db.ErrHistoryChanged) {
			usage, _ = a.usage.read(thread.Path)
		}
		conv.Usage = usage
	}
	if err := turn.persistTitle(ctx, native, id); err != nil {
		return err
	}
	conv.AddTurn(last)
	if turn.command {
		if err := a.b.replaceLive(id, conv); err != nil {
			return err
		}
	}
	for _, message := range conv.Messages {
		var info map[string]any
		if err := json.Unmarshal(message.Data, &info); err != nil {
			return err
		}
		if err := a.b.publishMessage(id, info, nil); err != nil {
			return err
		}
	}
	for _, part := range conv.Parts {
		var fields map[string]any
		if err := json.Unmarshal(part.Data, &fields); err != nil {
			return err
		}
		if err := a.b.publishMessage(id, nil, []map[string]any{fields}); err != nil {
			return err
		}
	}
	if last.Status == codexappserver.TurnFailed {
		turn.failed = true
	}
	turn.cancelled = last.Status == codexappserver.TurnInterrupted
	return nil
}

// Readers can lag an ACP completion or infer "interrupted" merely because
// their own app-server never loaded the active writer. Wait for native terminal
// proof; retrying these reads never replays a mutation.
func acpFinalTurn(ctx context.Context, native *codexappserver.Client, id string, turn *acpTurn, cancelled bool) (*codexappserver.Turn, error) {
	for {
		turns, err := native.ListTurns(ctx, id, "notLoaded")
		if err != nil && !acpHistoryPending(err) {
			return nil, err
		}
		// Another turn may already follow this one, so prefer proof of identity
		// over the latest turn.
		own := turn.nativeID
		if own == "" && turn.command && len(turn.items) > 0 {
			if own, err = turn.nativeTurnOf(ctx, native, id); err != nil {
				return nil, err
			}
		}
		index := slices.IndexFunc(turns, func(t codexappserver.Turn) bool { return own != "" && t.ID == own })
		if index >= 0 {
			if acpTurnSettled(&turns[index], cancelled) {
				return &turns[index], nil
			}
		} else if turn.autonomous {
			if cancelled || len(turn.items) == 0 {
				return nil, nil // Codex does not store a reply that was cut off
			}
		} else if len(turns) == 0 {
			if cancelled || turn.command {
				return nil, nil
			}
		} else {
			last := turns[len(turns)-1]
			if last.ID == turn.baseTurn {
				if cancelled || turn.command {
					return nil, nil
				}
			} else if acpTurnSettled(&last, cancelled) {
				return &last, nil
			}
		}
		timer := time.NewTimer(25 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, fmt.Errorf("waiting for Codex native settlement: %w", ctx.Err())
		case <-timer.C:
		}
	}
}

func acpTurnSettled(turn *codexappserver.Turn, cancelled bool) bool {
	return turn.Status != codexappserver.TurnInProgress &&
		(turn.Status != codexappserver.TurnInterrupted || turn.CompletedAt > 0 || turn.Error != nil || cancelled)
}

func acpHistoryPending(err error) bool {
	var rpc *codexappserver.RPCError
	return errors.As(err, &rpc) && rpc.Code == -32600 &&
		(strings.Contains(rpc.Message, "not materialized") || strings.Contains(rpc.Message, "no rollout") ||
			strings.Contains(rpc.Message, "thread not loaded") || strings.Contains(rpc.Message, "invalid thread id"))
}
