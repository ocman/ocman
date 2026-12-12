package server

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/state"
)

// injectApprovalNotices restores persisted permission footnotes on history reads.
func injectApprovalNotices(ctx context.Context, platform, sessionID string, stateDB interface {
	ListApprovedPermissions(context.Context, string, string) ([]state.ApprovedPermission, error)
}, msgs *[]db.Message, parts *[]db.Part) {
	approved, err := stateDB.ListApprovedPermissions(ctx, platform, sessionID)
	if err != nil {
		return
	}
	// History is paginated, but the approval audit covers the whole session.
	// Keep older notices with their unloaded calls; the next history read will
	// include them once that page is loaded. Existing notices do not widen it.
	var oldestMessageAt int64
	for _, msg := range *msgs {
		var data struct {
			Role string `json:"role"`
		}
		if json.Unmarshal(msg.Data, &data) != nil || (data.Role != "user" && data.Role != "assistant") {
			continue
		}
		if msg.TimeCreated > 0 && (oldestMessageAt == 0 || msg.TimeCreated < oldestMessageAt) {
			oldestMessageAt = msg.TimeCreated
		}
	}
	added := false
	existing := make(map[string]struct{}, len(*msgs))
	for _, m := range *msgs {
		existing[m.ID] = struct{}{}
	}
	for _, p := range approved {
		if p.ApprovedAt < oldestMessageAt {
			continue
		}
		keyPart := p.PermissionID
		if keyPart == "" {
			keyPart = p.JudgeSessionID
		}
		id := "ocman-notice-" + keyPart
		if _, dup := existing[id]; dup {
			continue
		}
		patterns := p.Patterns
		if patterns == nil {
			patterns = []string{}
		}
		reasoning := p.Reasoning
		if p.UserApproved() {
			reasoning = ""
		}
		partData, _ := json.Marshal(map[string]interface{}{
			"type": "auto-approved", "permission": p.PermissionText, "patterns": patterns,
			"reasoning": reasoning, "approvedBy": p.ApprovedBy, "reply": p.Reply,
			"metadata": p.Metadata, "askedAt": p.AskedAt, "approvedAt": p.ApprovedAt,
		})
		*msgs = append(*msgs, db.Message{ID: id, SessionID: sessionID, TimeCreated: p.ApprovedAt, Data: json.RawMessage(`{"role":"notice"}`)})
		*parts = append(*parts, db.Part{ID: id + "-part", MessageID: id, SessionID: sessionID, TimeCreated: p.ApprovedAt, Data: partData})
		existing[id] = struct{}{}
		added = true
	}
	if added {
		slices.SortStableFunc(*msgs, func(a, b db.Message) int { return cmp.Compare(a.TimeCreated, b.TimeCreated) })
		slices.SortStableFunc(*parts, func(a, b db.Part) int { return cmp.Compare(a.TimeCreated, b.TimeCreated) })
	}
}

func injectHistoryNotice(sessionID, id string, at int64, data json.RawMessage, msgs *[]db.Message, parts *[]db.Part) {
	if slices.ContainsFunc(*msgs, func(m db.Message) bool { return m.ID == id }) {
		return
	}
	*msgs = append(*msgs, db.Message{ID: id, SessionID: sessionID, TimeCreated: at, Data: json.RawMessage(`{"role":"notice"}`)})
	*parts = append(*parts, db.Part{ID: id + "-part", MessageID: id, SessionID: sessionID, TimeCreated: at, Data: data})
	slices.SortStableFunc(*msgs, func(a, b db.Message) int { return cmp.Compare(a.TimeCreated, b.TimeCreated) })
	slices.SortStableFunc(*parts, func(a, b db.Part) int { return cmp.Compare(a.TimeCreated, b.TimeCreated) })
}
