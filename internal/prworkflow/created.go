package prworkflow

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/module"
	log "github.com/sirupsen/logrus"
)

// Transcript is the recent output of one session, in conversation order. A
// native subagent has its own.
type Transcript []db.Part

// Output is what a session and its subagents did recently.
type Output struct {
	// Target is the root session, which gets the links.
	Target      Target
	Transcripts []Transcript
	// CompletedAt is when the latest stored turn of the session read ended.
	CompletedAt time.Time
}

const (
	// storedTurnSlack allows for the time between a turn's end and its event.
	storedTurnSlack = 5 * time.Second
	// createdClockSkew allows for the forge's clock differing from this machine's.
	createdClockSkew = 2 * time.Minute
	// maxCreatedPRs bounds the forge reads one ended turn can cause.
	maxCreatedPRs     = 10
	createdPRDeadline = 10 * time.Second
)

var (
	// These only select commands worth checking. The forge's creation time
	// decides, so a command that merely mentions one of them links nothing.
	createPRCommand = regexp.MustCompile(`\bgh\b[^\n;|&]*?\spr\s+(?:create|new)\b|\btea\b[^\n;|&]*?\s(?:pulls?|pr)\s+(?:create|c)\b`)
	createPRAPI     = regexp.MustCompile(`[/\s]pulls(?:$|[^/\w-])`) // the collection, not one PR
	createPRWrite   = regexp.MustCompile(`\bPOST\b|\s(?:-[fFd]|--(?:raw-)?field|--input|--data(?:-\w+)?)\b`)
	prURL           = regexp.MustCompile(`https?://([\w.-]+(?::\d+)?)/([\w.-]+/[\w.-]+)/pulls?/(\d+)`)
)

type prRef struct {
	host, repo string
	number     int
}

// createdPR is a PR that a create command may have made between from and to.
type createdPR struct {
	prRef
	from, to time.Time
}

type toolCall struct {
	Type  string `json:"type"`
	Text  string `json:"text"`
	Tool  string `json:"tool"`
	State struct {
		Input struct {
			Command string `json:"command"`
		} `json:"input"`
		Output string `json:"output"`
		Error  string `json:"error"`
		Time   struct {
			Start int64 `json:"start"`
			End   int64 `json:"end"`
		} `json:"time"`
	} `json:"state"`
}

func (c toolCall) createsPR() bool {
	if c.Type != "tool" {
		return false
	}
	command := c.State.Input.Command
	return strings.HasSuffix(c.Tool, "create_pull_request") || createPRCommand.MatchString(command) ||
		createPRAPI.MatchString(command) && createPRWrite.MatchString(command)
}

// createdPRs finds the PRs t's create commands may have made. A command whose
// output was cut off names no PR, so what follows it is searched instead.
func createdPRs(t Transcript) []createdPR {
	var found []createdPR
	calls := make([]toolCall, len(t))
	for i, p := range t {
		_ = json.Unmarshal(p.Data, &calls[i]) // an unreadable part names no PR
	}
	for i, c := range calls {
		if !c.createsPR() {
			continue
		}
		start := c.State.Time.Start
		if start == 0 {
			start = t[i].TimeCreated
		}
		from := time.UnixMilli(start).Add(-createdClockSkew)
		to := time.UnixMilli(max(start, c.State.Time.End)).Add(createdClockSkew)
		refs := prRefs(c.State.Output + "\n" + c.State.Error)
		for _, later := range calls[i+1:] {
			if len(refs) > 0 {
				break
			}
			refs = prRefs(later.Text + "\n" + later.State.Output)
		}
		for _, ref := range refs {
			found = append(found, createdPR{ref, from, to})
		}
	}
	return found
}

func prRefs(text string) []prRef {
	var refs []prRef
	for _, m := range prURL.FindAllStringSubmatch(text, -1) {
		number, err := strconv.Atoi(m[3])
		if ref := (prRef{m[1], m[2], number}); err == nil && number > 0 && !slices.Contains(refs, ref) {
			refs = append(refs, ref)
		}
	}
	return refs
}

// Subscribe links the PRs a turn created. Agents are asked to link them, but
// often do not.
func (m *Module) Subscribe(b *module.Bus) {
	b.OnSessionIdle(func(_ context.Context, e module.SessionIdle) {
		if m.d.DB == nil || m.d.Output == nil {
			return
		}
		// The bus is synchronous, so events keep their order here. A turn ends
		// before its event, so nothing up to the previous event is this turn.
		// Without a previous event nothing stored is known to be this turn, so
		// every reread is used.
		ended := m.now()
		after := ended
		if previous, ok := m.turnEnds.Swap(e.SessionID, ended); ok {
			after = ended.Add(-storedTurnSlack)
			if last := previous.(time.Time); last.After(after) {
				after = last
			}
		}
		m.created.Go(func(ctx context.Context) {
			module.RunWithRecover("pr-created-links", func() { m.linkTurnPRs(ctx, e.Route, e.SessionID, after) })
		})
	})
}

// linkTurnPRs links the PRs of the turn that ended. The event can precede the
// turn's last output in history, so it reads again until a turn that ended later
// than after is stored. An interrupted turn, or a repeated event, may never
// bring one, so the rereads are bounded.
func (m *Module) linkTurnPRs(ctx context.Context, platform, id string, after time.Time) {
	for attempt := 0; ; attempt++ {
		out, err := m.d.Output(ctx, platform, id)
		if err == nil {
			m.linkCreatedPRs(ctx, out)
			if out.CompletedAt.After(after) {
				return
			}
		}
		if attempt == len(m.createdRetry) {
			if err != nil && ctx.Err() == nil {
				log.WithError(err).WithFields(log.Fields{"platform": platform, "session_id": id}).Warn("reading the turn's output for created PRs")
			}
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(m.createdRetry[attempt]):
		}
	}
}

// linkCreatedPRs links PRs created in a session's recent turns. Failed forge
// reads are retried when the next turn ends.
func (m *Module) linkCreatedPRs(ctx context.Context, out Output) {
	t := out.Target
	entry := log.WithFields(log.Fields{"platform": t.Platform, "session_id": t.SessionID})
	var found []createdPR
	for _, transcript := range out.Transcripts {
		found = append(found, createdPRs(transcript)...)
	}
	if len(found) == 0 {
		return
	}
	// One at a time: ending turns together must not flood the forge.
	m.createdMu.Lock()
	defer m.createdMu.Unlock()
	reads := 0
	// The newest are most likely unlinked.
	for _, c := range slices.Backward(found) {
		if reads == maxCreatedPRs || ctx.Err() != nil {
			return
		}
		entry := entry.WithFields(log.Fields{"forge_host": c.host, "repo": c.repo, "number": c.number})
		read, err := m.linkCreatedPR(ctx, t, c)
		if read {
			reads++
		}
		if err != nil && ctx.Err() == nil {
			entry.WithError(err).Warn("linking a PR the session created")
		}
	}
}

// linkCreatedPR reports whether it read the forge. Caller holds m.createdMu.
func (m *Module) linkCreatedPR(ctx context.Context, t Target, c createdPR) (bool, error) {
	conversation, err := m.conversationTarget(ctx, t)
	if err != nil {
		return false, err
	}
	if skip, err := m.skipCreated(ctx, conversation.SessionID, c.prRef); skip || err != nil {
		return false, err
	}
	if _, rejected := m.notCreated[c]; rejected {
		return false, nil
	}
	req := changeRequest{Host: c.host, Repo: c.repo, Number: c.number}
	rem, err := explicitRemote(req)
	if err != nil {
		return false, err
	}
	if _, ok := m.d.ResolveForge(rem); !ok {
		return false, nil // not a forge this machine can read
	}
	readCtx, cancel := context.WithTimeout(ctx, createdPRDeadline)
	l, err := m.externalLink(readCtx, conversation, req)
	cancel()
	if err != nil {
		return true, err
	}
	if l.PR.CreatedAt.Before(c.from) || l.PR.CreatedAt.After(c.to) {
		m.notCreated[c] = struct{}{}
		return true, nil
	}
	if m.d.AdmitChange != nil {
		release, err := m.d.AdmitChange(ctx, t.SessionID)
		if err != nil {
			return true, err
		}
		defer release()
	}
	// The conversation can have switched during the forge read.
	if conversation, err = m.conversationTarget(ctx, t); err != nil {
		return true, err
	}
	l.Platform, l.SessionID = conversation.Platform, conversation.SessionID
	m.mu.Lock()
	defer m.mu.Unlock()
	if skip, err := m.skipCreated(ctx, l.SessionID, c.prRef); skip || err != nil {
		return true, err
	}
	l.PR = m.confirmedMerge(ctx, l)
	return true, m.put(ctx, l)
}

// conversationTarget names the conversation that keys the links of execution t.
func (m *Module) conversationTarget(ctx context.Context, t Target) (Target, error) {
	if m.d.Conversation != nil {
		platform, id, err := m.d.Conversation(ctx, t.Platform, t.SessionID)
		if err != nil {
			return Target{}, err
		}
		t.Platform, t.SessionID = platform, id
	}
	if conversation, ok := m.routedConversation(ctx, t); ok {
		t.SessionID = conversation
	}
	return t, nil
}

// skipCreated reports a PR that is linked already, or that someone unlinked.
func (m *Module) skipCreated(ctx context.Context, conversation string, ref prRef) (bool, error) {
	links, err := m.links(ctx, conversation)
	if err != nil {
		return false, err
	}
	for _, l := range links {
		if strings.EqualFold(l.Remote.Host, ref.host) && strings.EqualFold(l.Remote.Repo, ref.repo) && l.Number == ref.number {
			return true, nil
		}
	}
	return m.hasReceipt(ctx, unlinkedReceipt(conversation, ref))
}

// unlinkedReceipt shares the import receipt table. It outlives the link, so
// that a created PR is not linked again after someone removed it.
func unlinkedReceipt(conversation string, ref prRef) string {
	return "unlinked:" + conversation + ":" + strings.ToLower(ref.host+"/"+ref.repo) + "#" + strconv.Itoa(ref.number)
}

func (m *Module) recordUnlinked(ctx context.Context, l Link) error {
	_, err := m.d.DB.SQL().ExecContext(ctx, `INSERT INTO pr_workflow_import VALUES(?) ON CONFLICT DO NOTHING`,
		unlinkedReceipt(l.SessionID, refOf(l.Remote, l.Number)))
	return err
}

func refOf(rem forge.Remote, number int) prRef { return prRef{rem.Host, rem.Repo, number} }
