package sessionhandoff

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
	log "github.com/sirupsen/logrus"
)

// workItem is one inventory entry with what the switch does about it.
type workItem struct {
	platforms.SwitchItem
	phase int    // stop order: held follow-ups, prompts, turn, subagents, background, native
	key   string // stable identity, so one token never confirms a different item
	when  string
	stop  func(context.Context) error
}

type inventory struct {
	items       []workItem
	interrupted bool
	rules       []platforms.PermissionRule
	autoApprove *bool
}

func (inv *inventory) add(item workItem) { inv.items = append(inv.items, item) }

func (inv *inventory) public() []platforms.SwitchItem {
	out := make([]platforms.SwitchItem, len(inv.items))
	for i, item := range inv.items {
		out[i] = item.SwitchItem
	}
	return out
}

// token binds a confirmation to this conversation, its active execution and
// exactly these items.
func (inv *inventory) token(root, binding string) string {
	h := sha256.New()
	fmt.Fprintf(h, "%q %q\n", root, binding)
	for _, item := range inv.items {
		fmt.Fprintf(h, "%q %q %q %q %q\n", item.Kind, item.Action, item.key, item.Description, item.when)
	}
	return hex.EncodeToString(h.Sum(nil))[:32]
}

// section describes stopped work for the destination, inside the quoted brief.
func (inv *inventory) section(platform string) []string {
	var lines []string
	for _, item := range inv.items {
		if item.Action != "stop" {
			continue
		}
		line := "- " + item.Kind + ": " + item.Description
		if item.when != "" {
			line += " (" + item.when + ")"
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return nil
	}
	lines = append([]string{"Ocman stopped this work on " + platform + " when the user switched platforms. Recreate only what is still needed, and verify the current state before re-running anything that is not safe to repeat:"}, lines...)
	if inv.interrupted {
		lines = append(lines, "The previous turn was interrupted before it finished. Check the working tree before continuing.")
	}
	return lines
}

func promptText(p platforms.LivePrompt, keys ...string) string {
	for _, key := range keys {
		if text, ok := p[key].(string); ok && strings.TrimSpace(text) != "" {
			return text
		}
	}
	return ""
}

func preview(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if r := []rune(text); len(r) > 120 {
		return string(r[:117]) + "..."
	}
	return text
}

// turnID names the running turn by the user message that started it, or ""
// when the loaded history holds none.
func turnID(d *platforms.SessionDetail) string {
	for i := len(d.Messages) - 1; i >= 0; i-- {
		msg := d.Messages[i]
		var data struct{ Role string }
		if !msg.Handoff && json.Unmarshal(msg.Data, &data) == nil && data.Role == "user" {
			return msg.ID
		}
	}
	return ""
}

// kind is the platform whose model, agent and reasoning names an execution
// on route uses.
func kind(p platforms.Platform, route string) platforms.ID {
	if native, ok := p.(interface{ NativeKind() platforms.ID }); ok {
		return native.NativeKind()
	}
	return platforms.ID(route).Base()
}

// carrySelections clears what a held follow-up selected for the previous
// platform that the destination cannot use, so it runs on the destination's
// default: a model the destination does not accept, an unqualified model of
// another kind of platform, and agent and reasoning names from another
// platform's vocabulary. It returns the cleared selections.
func carrySelections(from, to platforms.Platform, source, target string, m *state.QueuedMessage) []string {
	same := kind(from, source) == kind(to, target)
	var cleared []string
	if m.Model != "" {
		prefix, _ := platforms.SplitModel(m.Model)
		if _, err := platforms.ModelForConnection(platforms.ID(target), kind(to, target), m.Model); err != nil || prefix == "" && !same {
			m.Model, cleared = "", append(cleared, "model")
		}
	}
	if m.Agent != "" && !same {
		m.Agent, cleared = "", append(cleared, "agent")
	}
	if m.Reasoning != "" && !same {
		m.Reasoning, cleared = "", append(cleared, "reasoning")
	}
	return cleared
}

// clearedNote describes cleared selections in a confirmation item.
func clearedNote(cleared []string) string {
	switch len(cleared) {
	case 0:
		return ""
	case 1:
		return "; " + cleared[0] + " override cleared"
	}
	return "; " + strings.Join(cleared[:len(cleared)-1], ", ") + " and " + cleared[len(cleared)-1] + " overrides cleared"
}

// prompts reads pending permissions, preferring the authoritative list.
func prompts(ctx context.Context, p platforms.Platform, id string) ([]platforms.LivePrompt, error) {
	if live, ok := p.(platforms.PermissionRefresher); ok {
		return live.RefreshPermissions(ctx, id)
	}
	return p.ListPermissions(ctx, id)
}

// inventory lists what the previous platform still runs or holds for the
// session. Anything the switch could not stop, or cannot see, refuses the
// switch before any work is touched.
func (m *Module) inventory(ctx context.Context, from, to platforms.Platform, route, target, id string, d *platforms.SessionDetail) (*inventory, error) {
	inv := &inventory{}
	caps := from.Capabilities()
	name := from.DisplayName()
	abort := func(req platforms.AbortRequest) func(context.Context) error {
		return func(ctx context.Context) error { return m.Sessions.Abort(ctx, route, req) }
	}

	if nq, ok := from.(platforms.NativeQueue); ok {
		held, err := nq.NativeQueued(ctx, id)
		if err != nil && !errors.Is(err, platforms.ErrUnsupported) {
			return nil, fmt.Errorf("reading %s's held follow-ups: %w", name, err)
		}
		// Each follow-up is saved to Ocman's queue, after those already carried
		// and ahead of what Ocman held, before the platform drops it. A switch
		// that fails later leaves it queued on this execution.
		last := ""
		for _, msg := range held {
			if msg.HasImages {
				return nil, refuse("A follow-up held by %s has images, which can't move to another platform. Send or remove it, then switch.", name)
			}
			if owner, _ := platforms.SplitPlatformID(route); owner != "" && !caps.Handoff.NativeCancelReceipt {
				return nil, refuse("This owner cannot confirm native cancellations. Wait for the inbox to drain before switching.")
			}
			cancel := platforms.CancelNativeQueuedRequest{SessionID: id, ID: msg.ID, RequireReceipt: true}
			text, created := msg.Text, msg.CreatedAt
			inv.add(workItem{SwitchItem: platforms.SwitchItem{Kind: "queued", Action: "move", Description: preview(msg.Text)}, key: "native:" + msg.ID,
				stop: func(ctx context.Context) error {
					row := stagedCopy(route, id, msg.ID, text, created)
					if err := m.Store.InsertQueuedMessageAfter(ctx, row, last); err != nil {
						return fmt.Errorf("saving the follow-up before cancelling it: %w", err)
					}
					last = row.ID
					if m.QueueChanged != nil {
						defer m.QueueChanged(ctx, route, id)
					}
					if err := nq.CancelNativeQueued(ctx, cancel); err != nil {
						return err
					}
					return m.Store.ReleaseNativeCopy(context.WithoutCancel(ctx), row.ID)
				}})
		}
	}
	held, err := m.Store.ListQueuedMessages(ctx, route, id)
	if err != nil {
		return nil, err
	}
	for _, msg := range held {
		note := clearedNote(carrySelections(from, to, route, target, &msg))
		inv.add(workItem{SwitchItem: platforms.SwitchItem{Kind: "queued", Action: "move", Description: preview(msg.Text) + note}, key: msg.ID})
	}

	permissions, err := prompts(ctx, from, id)
	if err != nil {
		return nil, fmt.Errorf("listing pending permissions: %w", err)
	}
	for _, p := range permissions {
		pid := promptText(p, "id")
		if pid == "" {
			return nil, refuse("A pending permission on %s has no ID, so it can't be declined. Answer it, then switch.", name)
		}
		desc := cmp.Or(promptText(p, "title", "permission"), "A pending permission")
		inv.add(workItem{SwitchItem: platforms.SwitchItem{Kind: "permission", Action: "stop", Description: desc}, phase: 1, key: pid,
			stop: func(ctx context.Context) error {
				return m.Sessions.RespondPermission(ctx, route, platforms.RespondPermissionRequest{SessionID: id, PermissionID: pid, Reply: "reject"})
			}})
	}
	questions, err := from.ListQuestions(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("listing pending questions: %w", err)
	}
	for _, q := range questions {
		qid := promptText(q, "id")
		if qid == "" {
			return nil, refuse("A pending question on %s has no ID, so it can't be dismissed. Answer it, then switch.", name)
		}
		desc := "A pending question"
		if list, ok := q["questions"].([]any); ok && len(list) > 0 {
			if first, ok := list[0].(map[string]any); ok {
				desc = cmp.Or(promptText(first, "question", "header"), desc)
			}
		}
		inv.add(workItem{SwitchItem: platforms.SwitchItem{Kind: "question", Action: "stop", Description: desc}, phase: 1, key: qid,
			stop: func(ctx context.Context) error {
				return m.Sessions.RejectQuestion(ctx, route, platforms.RejectQuestionRequest{SessionID: id, RequestID: qid})
			}})
	}

	if d.Session.Status == db.StatusBusy {
		if !caps.Abort {
			return nil, refuse("%s can't stop its running turn. Wait for it to finish, then switch.", name)
		}
		// The abort is session-wide, so bind the confirmation to this turn.
		turn := turnID(d)
		if turn == "" {
			return nil, refuse("Ocman can't identify the turn running on %s, so it won't stop it. Wait for it to finish, then switch.", name)
		}
		inv.interrupted = true
		inv.add(workItem{SwitchItem: platforms.SwitchItem{Kind: "turn", Action: "stop", Description: "The response in progress"}, phase: 2, key: "turn:" + turn,
			stop: func(ctx context.Context) error { return m.stopTurn(ctx, from, route, id, turn) }})
	}
	for _, child := range d.SessionTree {
		if child.ID == id || child.Status != db.StatusBusy {
			continue
		}
		if !caps.Abort {
			return nil, refuse("%s can't stop a running subagent. Wait for it to finish, then switch.", name)
		}
		inv.add(workItem{SwitchItem: platforms.SwitchItem{Kind: "subagent", Action: "stop", Description: cmp.Or(child.Title, "A running subagent")}, phase: 3, key: child.ID,
			stop: abort(platforms.AbortRequest{SessionID: child.ID})})
	}

	tasks, listed, err := backgroundTasks(ctx, from, id)
	if err != nil {
		return nil, fmt.Errorf("listing background work: %w", err)
	}
	if !listed && d.Session.BackgroundTaskCount+d.Session.BackgroundServiceCount > 0 {
		return nil, unavailable("%s can't list this session's background work, so the switch can't stop it. Stop it there, then switch.", name)
	}
	for _, task := range tasks {
		kind := "task"
		if task.Lifecycle == "service" {
			kind = "service"
		}
		desc := cmp.Or(task.Description, task.Kind, "A background "+kind)
		if !caps.BackgroundTaskStop {
			return nil, refuse("%s can't stop the background %s %q. Stop it there, then switch.", name, kind, desc)
		}
		inv.add(workItem{SwitchItem: platforms.SwitchItem{Kind: kind, Action: "stop", Description: desc}, phase: 4, key: task.ID,
			stop: abort(platforms.AbortRequest{SessionID: id, TaskID: task.ID})})
	}

	if controller, ok := from.(platforms.NativeWorkController); ok {
		work, err := controller.NativeWork(ctx, id)
		if err != nil {
			log.WithError(err).WithFields(log.Fields{"session_id": id, "platform": route}).Warn("listing native work before a platform switch")
			return nil, unavailable("%s could not report this session's scheduled work, so the switch can't account for it. Retry, or update Ocman on the machine running it.", name)
		}
		for _, item := range work {
			if item.Kind == "job" {
				return nil, refuse("Wait for the running job to finish before switching platforms.")
			}
			workID := item.ID
			inv.add(workItem{SwitchItem: platforms.SwitchItem{Kind: cmp.Or(item.Kind, "native"), Action: "stop", Description: cmp.Or(item.Description, "Scheduled work")}, phase: 5, key: workID, when: item.When,
				stop: func(ctx context.Context) error { return m.Sessions.StopNativeWork(ctx, route, id, []string{workID}) }})
		}
	}

	if caps.PermissionRules {
		rules, err := from.PermissionRules(ctx, id)
		if err != nil && !errors.Is(err, platforms.ErrUnsupported) {
			return nil, fmt.Errorf("reading session permission rules: %w", err)
		}
		if err == nil && to.Capabilities().PermissionRules {
			inv.rules = append([]platforms.PermissionRule{}, rules...)
		}
		if len(rules) > 0 {
			if !to.Capabilities().PermissionRules {
				return nil, refuse("%s can't apply this session's permission rules. Reset them to the defaults, then switch.", to.DisplayName())
			}
			var key strings.Builder
			for _, rule := range rules {
				fmt.Fprintf(&key, "%q %q %q;", rule.Permission, rule.Pattern, rule.Action)
			}
			inv.add(workItem{SwitchItem: platforms.SwitchItem{Kind: "rules", Action: "move", Description: fmt.Sprintf("%d session permission rule(s)", len(rules))}, phase: 6, key: key.String()})
		}
	}
	if m.AutoApprove != nil {
		enabled, overridden, err := m.AutoApprove(ctx, route, id, nil)
		if err != nil && !errors.Is(err, platforms.ErrUnsupported) {
			return nil, fmt.Errorf("reading session auto-approve: %w", err)
		}
		if overridden {
			inv.autoApprove = &enabled
			mode := map[bool]string{true: "on", false: "off"}[enabled]
			inv.add(workItem{SwitchItem: platforms.SwitchItem{Kind: "rules", Action: "move", Description: "Auto-approve " + mode}, phase: 6, key: "auto-approve:" + mode})
		}
	}
	slices.SortStableFunc(inv.items, func(a, b workItem) int { return cmp.Compare(a.phase, b.phase) })
	return inv, nil
}

// backgroundTasks lists the session's background tasks. listed is false when
// the platform cannot list them at all.
func backgroundTasks(ctx context.Context, p platforms.Platform, id string) ([]db.BackgroundTask, bool, error) {
	manager, ok := p.(platforms.BackgroundTaskManager)
	if !ok {
		return nil, false, nil
	}
	snapshot, err := manager.BackgroundTasks(ctx, id)
	if errors.Is(err, platforms.ErrUnsupported) {
		return nil, false, nil
	}
	if err != nil || snapshot == nil {
		return nil, true, err
	}
	return snapshot.Tasks, true, nil
}
