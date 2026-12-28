package claudeprovider

import (
	"encoding/json"
	"maps"
	"time"

	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/providersupervisor"
)

// Stream converts one --include-partial-messages stream_event and returns
// what changed: the message a message_start opened, or the part a block
// start/delta grew. Partial parts carry their block's final id (the stream's
// content_block index is the converter's block ordinal), so the complete
// assistant line replaces them in place. Tool input deltas are not streamed;
// the tool part appears with the complete line.
func (c *Converter) Stream(raw []byte) (info, part map[string]any) {
	var s struct {
		Event struct {
			Type    string `json:"type"`
			Index   int    `json:"index"`
			Message struct {
				ID    string `json:"id"`
				Model string `json:"model"`
			} `json:"message"`
			Block struct {
				Type string `json:"type"`
			} `json:"content_block"`
			Delta struct {
				Type     string `json:"type"`
				Text     string `json:"text"`
				Thinking string `json:"thinking"`
			} `json:"delta"`
		} `json:"event"`
	}
	if json.Unmarshal(raw, &s) != nil {
		return nil, nil
	}
	e, ts := s.Event, time.Now().UnixMilli()
	if e.Type == "message_start" {
		if e.Message.ID == "" {
			return nil, nil
		}
		c.expectCompaction = false
		if c.cur == nil || c.cur.info["id"] != e.Message.ID {
			c.Finish()
			c.start(e.Message.ID, "assistant", ts)
			c.cur.info["providerID"], c.cur.info["modelID"] = "anthropic", e.Message.Model
		}
		return c.cur.info, nil
	}
	if c.cur == nil || c.cur.info["role"] != "assistant" || c.cur.info["summary"] == true {
		return nil, nil
	}
	var kind, text string
	switch {
	case e.Type == "content_block_start" && e.Block.Type == "text", e.Delta.Type == "text_delta":
		kind, text = "text", e.Delta.Text
	case e.Type == "content_block_start" && e.Block.Type == "thinking", e.Delta.Type == "thinking_delta":
		kind, text = "reasoning", e.Delta.Thinking
	default:
		return nil, nil
	}
	p := c.partial(e.Index, kind, ts)
	if p == nil {
		return nil, nil
	}
	p["text"] = p["text"].(string) + text
	return nil, p
}

// partial returns the streamed part for block index, creating it. A block
// whose complete line already arrived is not streamed again.
func (c *Converter) partial(index int, kind string, ts int64) map[string]any {
	g := c.cur
	if index < g.block {
		return nil
	}
	msg := g.info["id"].(string)
	id := partID(msg, index)
	if i := g.find(id); i >= 0 {
		return g.parts[i]
	}
	// ponytail: thinking the CLI later stores empty (signature only) keeps
	// its streamed text live until the transcript is re-read.
	p := map[string]any{"id": id, "messageID": msg, "sessionID": c.SessionID, "type": kind, "text": "",
		"time": map[string]any{"start": ts}}
	g.parts, g.times = append(g.parts, p), append(g.times, ts)
	return p
}

// Link records that a Task/Agent call spawned the child session and returns
// the call's open part with the link in its metadata, nil when it is not open.
func (c *Converter) Link(toolUseID, child string) map[string]any {
	if c.Children == nil {
		c.Children = map[string]string{}
	}
	c.Children[toolUseID] = child
	if c.cur == nil || c.cur.tools[toolUseID] == nil {
		return nil
	}
	c.cur.tools[toolUseID]["metadata"].(map[string]any)["sessionId"] = child
	for _, p := range c.cur.parts {
		if p["callID"] == toolUseID {
			return p
		}
	}
	return nil
}

// publish upserts a live message and its changed parts into session id's view.
func (l *live) publish(id string, info map[string]any, parts []map[string]any) {
	if info != nil {
		l.emit(id, "m:"+info["id"].(string), "message.updated", map[string]any{"info": info})
	}
	for _, part := range parts {
		l.publishPart(id, part)
	}
}

// publishPart publishes a part whole when it is new or done, and only the text
// added to the published version while it streams. The view always keeps the
// whole part.
func (l *live) publishPart(id string, part map[string]any) {
	if err := l.tryPublishPart(id, part); err != nil {
		l.publishFailed(id, err)
	}
}

// tryPublishPart is publishPart for a caller that handles a refusal itself.
func (l *live) tryPublishPart(id string, part map[string]any) error {
	data, err := json.Marshal(map[string]any{"part": part})
	if err != nil {
		return err
	}
	entry := viewEntry{key: "p:" + part["id"].(string), part: providersupervisor.StreamedPart(part),
		event: providerprotocol.Event{Type: "message.part.updated", Properties: data}}
	published := func() map[string]any {
		l.mu.Lock()
		defer l.mu.Unlock()
		return l.viewPartLocked(id, entry.key)
	}
	return l.sup.PublishPart(entry.event, part, published, func(delta bool) { l.applyPart(id, entry, delta) })
}

func (l *live) viewPartLocked(id, key string) map[string]any {
	for _, v := range l.view[id] {
		if v.key == key {
			return v.part
		}
	}
	return nil
}

// applyPart records a published part. A delta whose part left the view
// meanwhile keeps it out, so the next chunk publishes the part whole.
func (l *live) applyPart(id string, entry viewEntry, delta bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !delta || l.viewPartLocked(id, entry.key) != nil {
		l.recordLocked(id, entry)
	}
}

// openInfo is info as published while its message is still open. The
// converter stamps time.completed on every line, since a stored transcript
// has no other end, but a v1 message has one only once its step ended: the
// UI reads a completed message without a finish reason (live lines carry no
// stop_reason) as a settled turn and drops the running indicators.
func openInfo(info map[string]any) map[string]any {
	t, ok := info["time"].(map[string]any)
	if info["role"] != "assistant" || info["summary"] == true || !ok || t["completed"] == nil {
		return info
	}
	out := maps.Clone(info)
	out["time"] = map[string]any{"created": t["created"]}
	return out
}

// closeOpen publishes the open assistant messages of p's session and its
// subagents with their completion: a result line ends the model's turn, and
// the live view replayed to a browser must not keep them open.
func (l *live) closeOpen(p *proc) {
	convs := []*Converter{p.conv}
	for _, c := range p.children {
		l.mu.Lock()
		active := l.status[c.SessionID].Status == "busy"
		l.mu.Unlock()
		if active {
			convs = append(convs, c)
		}
	}
	for _, c := range convs {
		if info, _ := c.Live(); info != nil && info["role"] == "assistant" {
			l.publish(c.SessionID, info, nil)
		}
	}
}

// system handles the CLI's system lines: task_started links a subagent to its
// spawning call (its transcript is subagents/agent-<task_id>.jsonl, the
// index's child id) and init reports the session's skills.
func (l *live) system(p *proc, raw []byte) {
	l.observeNativeMode(p, raw)
	l.subagentEvent(p, raw)
	l.sdkSystem(p, raw)
	var s struct {
		Subtype  string   `json:"subtype"`
		Parent   string   `json:"parent_tool_use_id"`
		Skills   []string `json:"skills"`
		Commands []string `json:"slash_commands"`
	}
	if json.Unmarshal(raw, &s) != nil {
		return
	}
	switch s.Subtype {
	case "init":
		l.cmds.observeSkills(p.dir, s.Skills)
		l.cmds.observeCommands(p.dir, s.Commands)
	case "compact_boundary":
		conv := p.conv
		if s.Parent != "" {
			conv = p.children[s.Parent]
		}
		if conv != nil {
			conv.ExpectCompaction()
		}
	}
}

// started records that the CLI began an input (its replay echo): the session
// now has a transcript, so a respawn must --resume it even if this first
// turn never reaches its result.
//
// A failed update latches the turn as failed and stops the child: Claude
// has a transcript ocman could not record, so the turn must not settle as
// success, and the next launch records it before resuming (spawnLocked).
func (l *live) started(p *proc, input string) {
	l.mu.Lock()
	if p.pending[input] {
		p.aborted, p.deferredResult, p.ended = false, nil, false
	}
	delete(p.pending, input)
	err := l.markStartedLocked(p.id)
	if err != nil {
		p.startErr = err
		l.unrecorded[p.id] = true
		_ = p.cmd.Process.Kill()
	}
	l.mu.Unlock()
	if err != nil {
		if err := l.errorMessage(p.id, err.Error()); err != nil {
			l.publishFailed(p.id, err)
		}
	}
}

// markStartedLocked records that the session has a transcript to --resume.
// A failure is returned: a respawn would otherwise reuse --session-id.
func (l *live) markStartedLocked(id string) error {
	l.syncOwnedLocked()
	if o := l.owned[id]; o == nil || (o.Started && o.ForkOf == "" && (o.ProjectRoot != "" || l.opts.ProjectRoot == "")) {
		return nil
	}
	return l.updateOwnedLocked(func() {
		if o := l.owned[id]; o != nil {
			o.Started, o.ForkOf = true, ""
			if o.ProjectRoot == "" {
				o.ProjectRoot = l.opts.ProjectRoot
			}
		}
	})
}
