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

// resolveTaskChildren maps native child IDs to Ocman IDs within one physical
// source. Unbound children are omitted; reads never allocate identities.
func (a *Adapter) resolveTaskChildren(ctx context.Context, source sessioncatalog.Source, natives []string) (map[string]string, error) {
	out := map[string]string{}
	if len(natives) == 0 {
		return out, nil
	}
	rows, err := a.store.FindBindings(ctx, source, natives)
	if err != nil {
		return nil, err
	}
	for native, row := range rows {
		if !row.Purged && row.CreationState == sessioncatalog.Ready {
			out[native] = row.ID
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
		state, native := taskState(data)
		if state == nil {
			continue
		}
		tasks = append(tasks, task{i, data, state, native})
		if native != "" && !sessioncatalog.IsID(native) {
			natives = append(natives, native)
		}
	}
	resolved, err := a.resolveTaskChildren(ctx, source, natives)
	if err != nil {
		return err
	}
	for _, t := range tasks {
		id := resolved[t.native]
		if sessioncatalog.IsID(t.native) {
			id = t.native
		}
		if !setTaskSession(t.state, id) {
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
	state, native := taskState(part)
	if state == nil {
		return raw, nil
	}
	id := ""
	if sessioncatalog.IsID(native) {
		id = native
	} else if native != "" {
		resolved, err := a.resolveTaskChildren(ctx, a.catalogSource(), []string{native})
		if err != nil {
			return nil, err
		}
		id = resolved[native]
	}
	if !setTaskSession(state, id) {
		return raw, nil
	}
	return json.Marshal(root)
}

func nested(value map[string]any, key string) map[string]any {
	child, _ := value[key].(map[string]any)
	return child
}
