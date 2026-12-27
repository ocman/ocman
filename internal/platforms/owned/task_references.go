package owned

import (
	"context"
	"encoding/json"
	"regexp"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/sessioncatalog"
)

// TaskSessionField is the task tool part metadata field naming the child's
// Ocman session ID. Native child IDs inside tool payloads stay opaque
// provider data; browsers address subagents only through this field.
const TaskSessionField = "ocmanSessionId"

var taskTools = map[string]bool{"task": true, "mcp_task": true, "Task": true, "mcp_Task": true}

var taskOutputReference = regexp.MustCompile(`task_id:\s*(ses_[^\s)]+)`)

// taskState returns a task tool part's state and the native child it names,
// in the order the platforms report it: the spawned ID in the output wins
// over the resume hint in the input.
func taskState(part map[string]any) (map[string]any, string) {
	if part["type"] != "tool" {
		return nil, ""
	}
	if tool, _ := part["tool"].(string); !taskTools[tool] {
		return nil, ""
	}
	state, _ := part["state"].(map[string]any)
	if state == nil {
		return nil, ""
	}
	switch output := state["output"].(type) {
	case string:
		if match := taskOutputReference.FindStringSubmatch(output); match != nil {
			return state, match[1]
		}
	case map[string]any:
		if id, _ := output["task_id"].(string); id != "" {
			return state, id
		}
	}
	if input, _ := state["input"].(map[string]any); input != nil {
		if id, _ := input["task_id"].(string); id != "" {
			return state, id
		}
	}
	if metadata, _ := state["metadata"].(map[string]any); metadata != nil {
		for _, key := range []string{"sessionId", "taskId", "task_id"} {
			if id, _ := metadata[key].(string); id != "" {
				return state, id
			}
		}
	}
	return state, ""
}

// setTaskSession records the child's Ocman ID, or removes a stale one when
// the native child is not bound yet.
func setTaskSession(state map[string]any, id string) bool {
	metadata, _ := state["metadata"].(map[string]any)
	if current, _ := metadata[TaskSessionField].(string); current == id {
		return false
	}
	if id == "" {
		delete(metadata, TaskSessionField)
		return true
	}
	if metadata == nil {
		metadata = map[string]any{}
		state["metadata"] = metadata
	}
	metadata[TaskSessionField] = id
	return true
}

// workflowAgents returns the agents listed on a workflow tool part. Each names
// its native session in sessionId.
func workflowAgents(part map[string]any) []map[string]any {
	if tool, _ := part["tool"].(string); part["type"] != "tool" || tool != "workflow" {
		return nil
	}
	listed, _ := nested(nested(part, "state"), "metadata")["workflowAgents"].([]any)
	var agents []map[string]any
	for _, entry := range listed {
		if agent, ok := entry.(map[string]any); ok {
			agents = append(agents, agent)
		}
	}
	return agents
}

func workflowNatives(agents []map[string]any) []string {
	natives := make([]string, 0, len(agents))
	for _, agent := range agents {
		native, _ := agent["sessionId"].(string)
		natives = append(natives, native)
	}
	return natives
}

// setWorkflowSessions records each bound agent's Ocman ID and drops stale ones.
func setWorkflowSessions(agents []map[string]any, resolved map[string]string) {
	for i, native := range workflowNatives(agents) {
		delete(agents[i], TaskSessionField)
		if id := resolved[native]; id != "" {
			agents[i][TaskSessionField] = id
		}
	}
}

// resolveTaskChildren maps child references to Ocman IDs within one physical
// source. A reference is a native ID or, when the model resumes a child it
// saw through ocman, an Ocman ID; both must name a ready, unpurged session of
// this source. Others are omitted; reads never allocate identities.
func (a *Adapter) resolveTaskChildren(ctx context.Context, source sessioncatalog.Source, refs []string) (map[string]string, error) {
	out := map[string]string{}
	var natives, ids []string
	for _, ref := range refs {
		if sessioncatalog.IsID(ref) {
			ids = append(ids, ref)
		} else if ref != "" {
			natives = append(natives, ref)
		}
	}
	usable := func(row sessioncatalog.Session) bool {
		return !row.Purged && row.CreationState == sessioncatalog.Ready && row.OwnerID == source.OwnerID &&
			row.Platform == source.Platform && row.SourceKey == source.SourceKey
	}
	if len(natives) > 0 {
		rows, err := a.store.FindBindings(ctx, source, natives)
		if err != nil {
			return nil, err
		}
		for native, row := range rows {
			if usable(row) {
				out[native] = row.ID
			}
		}
	}
	if len(ids) > 0 {
		rows, err := a.store.GetMany(ctx, ids)
		if err != nil {
			return nil, err
		}
		for id, row := range rows {
			if usable(row) {
				out[id] = row.ID
			}
		}
	}
	return out, nil
}

// projectTaskParts adds the child's Ocman ID to stored task tool parts.
func (a *Adapter) projectTaskParts(ctx context.Context, source sessioncatalog.Source, parts []db.Part) error {
	type task struct {
		index  int
		data   map[string]any
		state  map[string]any
		native string
		agents []map[string]any // a workflow part's agents instead of one child
	}
	var tasks []task
	var natives []string
	for i := range parts {
		if len(parts[i].Data) == 0 {
			continue
		}
		var data map[string]any
		if json.Unmarshal(parts[i].Data, &data) != nil {
			continue
		}
		if agents := workflowAgents(data); len(agents) > 0 {
			tasks = append(tasks, task{index: i, data: data, agents: agents})
			natives = append(natives, workflowNatives(agents)...)
			continue
		}
		state, native := taskState(data)
		if state == nil {
			continue
		}
		tasks = append(tasks, task{index: i, data: data, state: state, native: native})
		if native != "" {
			natives = append(natives, native)
		}
	}
	resolved, err := a.resolveTaskChildren(ctx, source, natives)
	if err != nil {
		return err
	}
	for _, t := range tasks {
		if t.agents != nil {
			setWorkflowSessions(t.agents, resolved)
		} else if !setTaskSession(t.state, resolved[t.native]) {
			continue
		}
		raw, err := json.Marshal(t.data)
		if err != nil {
			return err
		}
		parts[t.index].Data = raw
	}
	return nil
}

// projectTaskEvent adds the child's Ocman ID to a live task part event. The
// part sits under properties, or payload.properties on the global stream.
func (a *Adapter) projectTaskEvent(ctx context.Context, raw []byte) ([]byte, error) {
	var root map[string]any
	if json.Unmarshal(raw, &root) != nil {
		return raw, nil
	}
	var part map[string]any
	for _, container := range []map[string]any{root, nested(root, "payload")} {
		if found, _ := nested(container, "properties")["part"].(map[string]any); found != nil {
			part = found
			break
		}
	}
	if agents := workflowAgents(part); len(agents) > 0 {
		resolved, err := a.resolveTaskChildren(ctx, a.catalogSource(), workflowNatives(agents))
		if err != nil {
			return nil, err
		}
		setWorkflowSessions(agents, resolved)
		return json.Marshal(root)
	}
	state, native := taskState(part)
	if state == nil {
		return raw, nil
	}
	resolved, err := a.resolveTaskChildren(ctx, a.catalogSource(), []string{native})
	if err != nil {
		return nil, err
	}
	if !setTaskSession(state, resolved[native]) {
		return raw, nil
	}
	return json.Marshal(root)
}

func nested(value map[string]any, key string) map[string]any {
	child, _ := value[key].(map[string]any)
	return child
}
