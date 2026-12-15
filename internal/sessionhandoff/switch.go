package sessionhandoff

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/identity"
	"github.com/ocman/ocman/internal/state"
	log "github.com/sirupsen/logrus"
)

// Mutator is the session service subset a switch uses to stop work and carry
// rules. Session mutations go through it, never straight to an adapter.
type Mutator interface {
	Abort(ctx context.Context, platform string, req platforms.AbortRequest) error
	RespondPermission(ctx context.Context, platform string, req platforms.RespondPermissionRequest) error
	RejectQuestion(ctx context.Context, platform string, req platforms.RejectQuestionRequest) error
	SetPermissionRules(ctx context.Context, platform string, req platforms.SetPermissionRulesRequest) error
	StopNativeWork(ctx context.Context, platform, sessionID string, ids []string) error
}

// SwitchRequest names the active execution a send arrived on and the platform
// the conversation should continue on.
type SwitchRequest struct {
	// Source and ID are the resolved route and core ID of the active execution.
	Source, ID string
	Target     string
	// Confirm is the token of the inventory the user agreed to stop or move.
	Confirm string
}

// errTurnChanged reports that the running turn is not the one the user agreed
// to stop.
var errTurnChanged = errors.New("the running turn changed")

// ErrSwitching defers sends that do not hold the conversation's mutation lock,
// such as queue drains, while a switch stops the previous platform's work.
var ErrSwitching = errors.New("conversation is switching platforms")

const (
	historyWindow  = 100
	settleTimeout  = 10 * time.Second
	settleInterval = 200 * time.Millisecond
)

// Switching reports whether a switch is stopping work for the conversation
// whose public ID is root.
func (m *Module) Switching(root string) bool {
	_, ok := m.switching.Load(root)
	return ok
}

type switchError struct {
	status int
	msg    string
}

func (e *switchError) Error() string { return e.msg }

func refuse(format string, args ...any) error {
	return &switchError{http.StatusConflict, fmt.Sprintf(format, args...)}
}

func unavailable(format string, args ...any) error {
	return &switchError{http.StatusServiceUnavailable, fmt.Sprintf(format, args...)}
}

func writeSwitchError(w http.ResponseWriter, err error) {
	var refused *switchError
	if errors.As(err, &refused) {
		http.Error(w, refused.msg, refused.status)
		return
	}
	httpx.WritePlatformError(w, "checking work before a platform switch", err)
}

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

func newQueueID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "q_" + hex.EncodeToString(b[:])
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
			cancel := platforms.CancelNativeQueuedRequest{SessionID: id, ID: msg.ID}
			text, created := msg.Text, msg.CreatedAt
			inv.add(workItem{SwitchItem: platforms.SwitchItem{Kind: "queued", Action: "move", Description: preview(msg.Text)}, key: "native:" + msg.ID,
				stop: func(ctx context.Context) error {
					row := state.QueuedMessage{ID: newQueueID(), Platform: route, SessionID: id, Text: text, CreatedAt: created}
					if err := m.Store.InsertQueuedMessageAfter(ctx, row, last); err != nil {
						return fmt.Errorf("saving the follow-up before cancelling it: %w", err)
					}
					if err := nq.CancelNativeQueued(ctx, cancel); err != nil {
						// Still held there, or already delivered: keep no second copy.
						if _, derr := m.Store.DeleteQueuedMessage(context.WithoutCancel(ctx), row.ID); derr != nil {
							log.WithError(derr).WithFields(log.Fields{"session_id": id, "platform": route}).Error("removing a follow-up the platform kept")
						}
						return err
					}
					last = row.ID
					if m.QueueChanged != nil {
						m.QueueChanged(ctx, route, id)
					}
					return nil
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
		if len(rules) > 0 {
			if !to.Capabilities().PermissionRules {
				return nil, refuse("%s can't apply this session's permission rules. Reset them to the defaults, then switch.", to.DisplayName())
			}
			inv.rules = rules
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

// stopTurn aborts the running turn only if it is still the confirmed one. A
// turn that ended on its own needs no abort.
func (m *Module) stopTurn(ctx context.Context, from platforms.Platform, route, id, turn string) error {
	d, err := from.Session(ctx, id, historyWindow, 0)
	if err != nil {
		return err
	}
	if d == nil || d.Session == nil {
		return platforms.ErrNotFound
	}
	if d.Session.Status != db.StatusBusy {
		return nil
	}
	if turnID(d) != turn {
		return errTurnChanged
	}
	return m.Sessions.Abort(ctx, route, platforms.AbortRequest{SessionID: id})
}

// stop ends every stoppable item in phase order. Work that already ended is
// not an error.
func (m *Module) stop(ctx context.Context, inv *inventory, route, id string) error {
	for _, item := range inv.items {
		if item.stop == nil {
			continue
		}
		err := item.stop(ctx)
		if err == nil || errors.Is(err, platforms.ErrNotFound) {
			continue
		}
		if errors.Is(err, errTurnChanged) {
			return err
		}
		log.WithError(err).WithFields(log.Fields{"session_id": id, "platform": route, "kind": item.Kind}).Warn("stopping work before a platform switch")
		e := &switchError{http.StatusConflict, fmt.Sprintf("Could not stop %s %q: %v. The conversation did not switch.", item.Kind, item.Description, err)}
		if errors.Is(err, platforms.ErrPlatformUnreachable) || errors.Is(err, platforms.ErrRemoteOffline) {
			e.status = http.StatusServiceUnavailable
		}
		return e
	}
	return nil
}

// remaining re-reads the previous execution and names anything still running
// or held, or "" when it has fully stopped.
func remaining(ctx context.Context, from platforms.Platform, id string) (string, error) {
	d, err := from.Session(ctx, id, 1, 0)
	if err != nil {
		return "", err
	}
	if d == nil || d.Session == nil {
		return "", platforms.ErrNotFound
	}
	if d.Session.Status == db.StatusBusy {
		return "the running turn", nil
	}
	for _, child := range d.SessionTree {
		if child.ID != id && child.Status == db.StatusBusy {
			return "a subagent", nil
		}
	}
	if pending, err := prompts(ctx, from, id); err != nil || len(pending) > 0 {
		return "a permission prompt", err
	}
	if pending, err := from.ListQuestions(ctx, id); err != nil || len(pending) > 0 {
		return "a question", err
	}
	tasks, listed, err := backgroundTasks(ctx, from, id)
	if err != nil || len(tasks) > 0 || !listed && d.Session.BackgroundTaskCount+d.Session.BackgroundServiceCount > 0 {
		return "background work", err
	}
	if controller, ok := from.(platforms.NativeWorkController); ok {
		if work, err := controller.NativeWork(ctx, id); err != nil || len(work) > 0 {
			return "scheduled work", err
		}
	}
	if nq, ok := from.(platforms.NativeQueue); ok {
		held, err := nq.NativeQueued(ctx, id)
		if errors.Is(err, platforms.ErrUnsupported) {
			err = nil
		}
		if err != nil || len(held) > 0 {
			return "a held follow-up", err
		}
	}
	return "", nil
}

// verify waits briefly for status to catch up with the stops. A platform that
// still reports work, or cannot be read, refuses the switch.
func (m *Module) verify(ctx context.Context, from platforms.Platform, route, id string) error {
	deadline := time.Now().Add(cmp.Or(m.settle, settleTimeout))
	for {
		left, err := remaining(ctx, from, id)
		if err != nil {
			log.WithError(err).WithFields(log.Fields{"session_id": id, "platform": route}).Warn("verifying stopped work before a platform switch")
			return unavailable("Could not confirm that %s stopped this session's work. The conversation did not switch.", from.DisplayName())
		}
		if left == "" {
			return nil
		}
		if time.Now().After(deadline) {
			return refuse("%s still reports %s after stopping it. The conversation did not switch.", from.DisplayName(), left)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(settleInterval):
		}
	}
}

// destination picks the execution to continue on: a settled earlier binding on
// the target platform, or none when one must be created. after is the newest
// segment whose context that binding already received.
func (m *Module) destination(ctx context.Context, to platforms.Platform, target, directory string, history []Segment) (Segment, int, error) {
	next := Segment{Platform: target}
	for _, prev := range history {
		if prev.Platform != target {
			continue
		}
		prior, err := to.Session(ctx, prev.Binding, 1, 0)
		if err != nil {
			return next, 0, fmt.Errorf("checking previous session: %w", err)
		}
		ready, err := m.settled(ctx, target, prior)
		if err != nil {
			return next, 0, unavailable("Could not check the destination queue. Retry the switch when connected.")
		}
		if !ready || prior.Session.Directory != directory || prior.TotalMessages != int(prev.End.Int64) {
			return next, 0, refuse("Previous platform session is busy or changed independently")
		}
		next.Binding = prev.Binding
		next.Start = prior.TotalMessages
		// Selecting a platform does not mean it received the handoff.
		for _, past := range history {
			if past.Binding == next.Binding && past.Confirmed {
				return next, past.Seq, nil
			}
		}
		return next, -1, nil
	}
	return next, -1, nil
}

// survey reads the previous execution and lists its work. When the request
// does not confirm exactly that work it answers with a fresh confirmation.
// ok is false when the response has been written.
func (m *Module) survey(ctx context.Context, w http.ResponseWriter, from, to platforms.Platform, req SwitchRequest, a Segment) (*platforms.SessionDetail, *inventory, bool) {
	d, err := from.Session(ctx, req.ID, historyWindow, 0)
	if err != nil {
		httpx.WritePlatformError(w, "reading conversation", err)
		return nil, nil, false
	}
	if d == nil || d.Session == nil || d.Session.ParentID != "" || d.Session.Directory == "" || d.TotalMessages < a.Start {
		http.Error(w, "Only a root session with a working directory can switch platforms", http.StatusConflict)
		return nil, nil, false
	}
	inv, err := m.inventory(ctx, from, to, req.Source, req.Target, req.ID, d)
	if err != nil {
		writeSwitchError(w, err)
		return nil, nil, false
	}
	if token := inv.token(a.Root, req.ID); len(inv.items) > 0 && req.Confirm != token {
		httpx.WriteJSONStatus(w, http.StatusConflict, platforms.SwitchConfirmation{Code: platforms.SwitchConfirmCode, Token: token, Items: inv.public()})
		return nil, nil, false
	}
	return d, inv, true
}

// SwitchForSend moves the conversation to req.Target before a send. It stops
// the previous platform's work after the user confirmed the inventory, moves
// what Ocman holds, records the transfer brief and commits the new binding.
// It returns the segment to send to and whether the platform changed. When ok
// is false the response has been written and nothing was switched.
func (m *Module) SwitchForSend(w http.ResponseWriter, r *http.Request, req SwitchRequest) (next Segment, switched, ok bool) {
	ctx := r.Context()
	owner, _ := platforms.SplitPlatformID(req.Source)
	targetOwner, _ := platforms.SplitPlatformID(req.Target)
	if !identity.IsSessionID(req.ID) || owner != targetOwner || m.Store == nil {
		http.Error(w, "Switching requires an Ocman session on the same machine", http.StatusBadRequest)
		return
	}
	a := Current(ctx)
	if a.Root == "" {
		a = Segment{Root: req.ID, Binding: req.ID, Platform: req.Source}
	}
	if req.Target == req.Source {
		return a, false, true
	}
	from, found := m.Lookup(platforms.ID(req.Source))
	to, available := m.Lookup(platforms.ID(req.Target))
	if !found || !available || !to.Capabilities().Composer || m.Sessions == nil {
		http.Error(w, "Platform unavailable", http.StatusServiceUnavailable)
		return
	}
	// Hold queue admission, drains and native follow-ups off the old execution
	// until the new binding is committed. A first switch's root is this
	// execution, so it fences the same key as admission before any segment.
	// Deliveries already admitted finish first; the inventory sees their turn.
	end, err := m.beginSwitch(ctx, a.Root)
	if err != nil {
		writeSwitchError(w, err)
		return
	}
	defer end()
	d, inv, surveyed := m.survey(ctx, w, from, to, req, a)
	if !surveyed {
		return
	}
	history, err := m.closed(ctx, a.Root)
	if err != nil {
		httpx.ServerError(w, "reading session bindings", err)
		return
	}
	next, after, err := m.destination(ctx, to, req.Target, d.Session.Directory, history)
	if err != nil {
		writeSwitchError(w, err)
		return
	}

	if err := m.stop(ctx, inv, req.Source, req.ID); err != nil {
		if errors.Is(err, errTurnChanged) {
			// Ask again about the work running now.
			req.Confirm = ""
			if _, _, surveyed := m.survey(ctx, w, from, to, req, a); surveyed {
				http.Error(w, "The conversation changed while switching. Send again to switch.", http.StatusConflict)
			}
			return
		}
		writeSwitchError(w, err)
		return
	}
	if err := m.verify(ctx, from, req.Source, req.ID); err != nil {
		writeSwitchError(w, err)
		return
	}
	// Read again so the brief includes the interrupted turn's last output.
	if d, err = from.Session(ctx, req.ID, historyWindow, 0); err != nil {
		httpx.WritePlatformError(w, "reading conversation", err)
		return
	}
	count := d.TotalMessages
	if err := m.Merge(ctx, a, d, historyWindow, 0, after); err != nil {
		httpx.WritePlatformError(w, "building conversation history", err)
		return
	}
	if d.HistoryRetryOffset != nil {
		httpx.WritePlatformError(w, "building conversation history", platforms.ErrHistoryUnavailable)
		return
	}
	next.Pending = prompt(d, inv.section(from.DisplayName())...)
	if next.Binding == "" {
		created, err := m.Create(w, r, req.Target, platforms.CreateSessionRequest{Directory: d.Session.Directory, Title: d.Session.Title, Creation: &platforms.CreationIdentity{Origin: "user", RequestKey: fmt.Sprintf("handoff:%s:%d:%s", a.Root, a.Seq+1, req.Target)}})
		if err != nil {
			httpx.WritePlatformError(w, "starting destination", err)
			return
		}
		if created == nil {
			return
		}
		if !identity.IsSessionID(created.ID) || created.ID == a.Root {
			http.Error(w, "Invalid destination identity", http.StatusConflict)
			return
		}
		next.Binding = created.ID
	}
	// Rules reach the destination before it becomes active, so it never runs
	// under looser permissions than the conversation had.
	if len(inv.rules) > 0 {
		if err := m.Sessions.SetPermissionRules(ctx, req.Target, platforms.SetPermissionRulesRequest{SessionID: next.Binding, Rules: inv.rules}); err != nil {
			httpx.WritePlatformError(w, "copying permission rules to the destination", err)
			return
		}
	}
	if inv.autoApprove != nil {
		if _, _, err := m.AutoApprove(ctx, req.Target, next.Binding, inv.autoApprove); err != nil {
			httpx.WritePlatformError(w, "copying auto-approve to the destination", err)
			return
		}
	}
	moved := 0
	linksMoved := func() {}
	src, dst := state.Key{Platform: req.Source, SessionID: req.ID}, state.Key{Platform: req.Target, SessionID: next.Binding}
	err = m.commit(ctx, a, next, count, func(ctx context.Context, tx *sql.Tx) error {
		moved, err = state.MoveQueuedMessagesTx(ctx, tx, src, dst, func(q *state.QueuedMessage) {
			carrySelections(from, to, req.Source, req.Target, q)
		})
		if err != nil || m.Switched == nil {
			return err
		}
		bindings := []string{a.Root, a.Binding, next.Binding}
		for _, prev := range history {
			bindings = append(bindings, prev.Binding)
		}
		linksMoved, err = m.Switched(ctx, tx, a.Root, req.Target, bindings)
		return err
	})
	if err != nil {
		httpx.ServerError(w, "saving platform switch", err)
		return
	}
	if moved > 0 && m.QueueChanged != nil {
		m.QueueChanged(ctx, req.Source, req.ID)
		m.QueueChanged(ctx, req.Target, next.Binding)
	}
	if linksMoved != nil {
		linksMoved()
	}
	next.Root, next.Seq = a.Root, a.Seq+1
	return next, true, true
}
