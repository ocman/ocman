package acpexec

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	acp "github.com/coder/acp-go-sdk"
	"github.com/google/uuid"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/providerprotocol"
)

type ElicitationOption struct {
	Label, Description string
	Value              any
}

type ElicitationField struct {
	Key, Title, Description string
	Options                 []ElicitationOption
	Values                  map[string]any
	Required, AllowOther    bool
}

type ElicitationParseOptions struct {
	StrictConstraints bool
	MaxFields         int
	RejectCodexSecret bool
}

func ParseElicitationSchema(schema json.RawMessage, opts ElicitationParseOptions) ([]ElicitationField, error) {
	var object struct {
		Properties map[string]json.RawMessage `json:"properties"`
		Required   []string                   `json:"required"`
	}
	if err := json.Unmarshal(schema, &object); err != nil {
		return nil, err
	}
	if opts.MaxFields > 0 && (len(object.Properties) == 0 || len(object.Properties) > opts.MaxFields) {
		return nil, platforms.ErrUnsupported
	}
	required := map[string]bool{}
	for _, key := range object.Required {
		if opts.MaxFields > 0 && object.Properties[key] == nil {
			return nil, platforms.ErrUnsupported
		}
		required[key] = true
	}
	keys := make([]string, 0, len(object.Properties))
	for key := range object.Properties {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	fields := make([]ElicitationField, 0, len(keys))
	for _, key := range keys {
		propRaw := object.Properties[key]
		if opts.StrictConstraints {
			var constraints map[string]json.RawMessage
			if json.Unmarshal(propRaw, &constraints) != nil {
				return nil, platforms.ErrUnsupported
			}
			for name := range constraints {
				switch name {
				case "type", "title", "description", "enum", "oneOf", "default":
				default:
					return nil, platforms.ErrUnsupported
				}
			}
		}
		var prop struct {
			Type, Title, Description string
			Enum                     []any
			OneOf                    []struct {
				Const              any
				Title, Description string
			}
			Meta struct {
				Codex struct{ IsSecret, IsOther bool } `json:"codex"`
			} `json:"_meta"`
		}
		if err := json.Unmarshal(propRaw, &prop); err != nil {
			if opts.StrictConstraints {
				return nil, platforms.ErrUnsupported
			}
			return nil, err
		}
		if (opts.RejectCodexSecret && prop.Meta.Codex.IsSecret) || (prop.Type != "string" && prop.Type != "boolean") {
			return nil, fmt.Errorf("ACP form field %q: %w", key, platforms.ErrUnsupported)
		}
		if opts.StrictConstraints && ((prop.Type == "boolean" && len(prop.Enum)+len(prop.OneOf) != 0) || (prop.Type == "string" && len(prop.Enum) != 0 && len(prop.OneOf) != 0)) {
			return nil, platforms.ErrUnsupported
		}
		f := ElicitationField{Key: key, Title: prop.Title, Description: prop.Description, Values: map[string]any{}, Required: required[key], AllowOther: opts.RejectCodexSecret && prop.Meta.Codex.IsOther}
		if f.Title == "" {
			f.Title = key
		}
		add := func(label, desc string, val any) {
			f.Values[label] = val
			f.Options = append(f.Options, ElicitationOption{Label: label, Description: desc, Value: val})
		}
		for _, opt := range prop.OneOf {
			if _, ok := opt.Const.(string); opts.StrictConstraints && !ok {
				return nil, platforms.ErrUnsupported
			}
			label := opt.Title
			if label == "" {
				label = fmt.Sprint(opt.Const)
			}
			add(label, opt.Description, opt.Const)
		}
		for _, val := range prop.Enum {
			if _, ok := val.(string); opts.StrictConstraints && !ok {
				return nil, platforms.ErrUnsupported
			}
			add(fmt.Sprint(val), "", val)
		}
		if prop.Type == "boolean" {
			add("true", "", true)
			add("false", "", false)
		}
		if opts.StrictConstraints && len(f.Options) != len(f.Values) {
			return nil, platforms.ErrUnsupported
		}
		if len(f.Values) == 0 {
			f.AllowOther = true
		}
		fields = append(fields, f)
	}
	return fields, nil
}

func ElicitationV1Questions(fields []ElicitationField, formMessage string, includeOptional bool) []map[string]any {
	out := make([]map[string]any, 0, len(fields))
	for _, f := range fields {
		options := make([]map[string]any, 0, len(f.Options))
		for _, o := range f.Options {
			options = append(options, map[string]any{"label": o.Label, "description": o.Description})
		}
		if includeOptional {
			text := f.Title
			if f.Description != "" {
				text += ": " + f.Description
			}
			if formMessage != "" {
				text = formMessage + "\n\n" + text
			}
			out = append(out, map[string]any{"question": text, "header": f.Title, "options": options, "multiple": false, "custom": f.AllowOther || len(options) == 0, "optional": !f.Required})
			continue
		}
		out = append(out, map[string]any{"question": f.Title, "header": f.Description, "options": options, "multiple": false, "custom": f.AllowOther || len(options) == 0})
	}
	return out
}

func ResolveElicitationContent(fields []ElicitationField, answerFor func(int, ElicitationField) []string, enforceRequired bool) (map[string]any, error) {
	content := map[string]any{}
	for i, f := range fields {
		answers := answerFor(i, f)
		if len(answers) == 0 {
			if enforceRequired && f.Required {
				return nil, errors.New("question needs one answer")
			}
			continue
		}
		if len(answers) != 1 {
			return nil, errors.New("ACP scalar question needs one answer")
		}
		v, known := f.Values[answers[0]]
		if !known {
			if !f.AllowOther && len(f.Values) > 0 {
				return nil, errors.New("ACP question answer was not offered")
			}
			v = answers[0]
		}
		content[f.Key] = v
	}
	return content, nil
}

// AcceptElicitation returns the accept response carrying content.
func AcceptElicitation(content map[string]any) (acp.CreateElicitationResponse, error) {
	raw, err := json.Marshal(map[string]any{"action": "accept", "content": content})
	if err != nil {
		return acp.CreateElicitationResponse{}, err
	}
	var accepted acp.CreateElicitationResponse
	err = json.Unmarshal(raw, &accepted)
	return accepted, err
}

type PermissionPropsOptions struct {
	MergeRawInput, AllowEditLocations, FallbackToCallID bool
	// Unwrap returns the command that rules match, without the agent's own
	// shell wrapper. It applies with MergeRawInput; nil keeps the command.
	Unwrap func(string) string
}

func PermissionProperties(req acp.RequestPermissionRequest, opts PermissionPropsOptions) map[string]any {
	metadata := map[string]any{}
	if opts.MergeRawInput {
		if raw, err := json.Marshal(req.ToolCall.RawInput); err == nil {
			var parsed map[string]any
			if json.Unmarshal(raw, &parsed) == nil && parsed != nil {
				metadata = parsed
			}
		}
	}
	metadata["acpToolCall"], metadata["acpOptions"] = req.ToolCall, req.Options
	kind, patterns := "acp_tool", []string{}
	toolKind, _ := req.ToolCall.Kind.Value()
	locations, _ := req.ToolCall.Locations.Value()
	if opts.MergeRawInput {
		if command := extractCommand(metadata); command != "" {
			if opts.Unwrap != nil {
				command = opts.Unwrap(command)
				metadata["command"] = command
			}
			kind, patterns = "bash", []string{providerprotocol.ExactPattern(command)}
		} else if opts.AllowEditLocations && toolKind == acp.ToolKindEdit {
			kind = "edit"
			for _, loc := range locations {
				patterns = append(patterns, providerprotocol.ExactPattern(loc.Path))
			}
		}
	} else if toolKind == acp.ToolKindExecute {
		rawInput, _ := req.ToolCall.RawInput.Value()
		if input, _ := decodeRaw(rawInput).(map[string]any); input != nil {
			if command := extractCommand(input); command != "" {
				kind, patterns, metadata["command"] = "bash", []string{providerprotocol.ExactPattern(command)}, command
			}
		}
	} else if opts.AllowEditLocations && toolKind == acp.ToolKindEdit {
		kind = "edit"
		for _, loc := range locations {
			if loc.Path != "" {
				patterns = append(patterns, providerprotocol.ExactPattern(loc.Path))
			}
		}
	}
	if len(patterns) == 0 {
		opaque := uuid.NewString()
		if opts.FallbackToCallID {
			opaque = string(req.ToolCall.ToolCallId)
		}
		patterns = []string{providerprotocol.ExactPattern(opaque)}
	}
	return map[string]any{"permission": kind, "patterns": patterns, "always": patterns, "metadata": metadata, "tool": map[string]any{"callID": req.ToolCall.ToolCallId}}
}

func SelectPermissionOption(options []acp.PermissionOption, accept bool) (acp.RequestPermissionResponse, bool) {
	cancelled := acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeCancelled()}
	want := acp.PermissionOptionKindRejectOnce
	if accept {
		want = acp.PermissionOptionKindAllowOnce
	}
	for _, opt := range options {
		if opt.Kind == want {
			return acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeSelected(opt.OptionId)}, true
		}
	}
	return cancelled, !accept
}

func extractCommand(m map[string]any) string {
	for _, key := range []string{"command", "CommandLine"} {
		if cmd, ok := m[key].(string); ok && cmd != "" {
			return cmd
		}
	}
	return ""
}

func MergeToolCallUpdate(tool *acp.SessionUpdateToolCall, u *acp.SessionToolCallUpdate) {
	MergeToolCall(tool, u)
}

func TextChunk(u acp.SessionUpdate) (text string, messageID *string, thought, ok bool) {
	switch {
	case u.AgentMessageChunk != nil && u.AgentMessageChunk.Content.Text != nil:
		return u.AgentMessageChunk.Content.Text.Text, (*string)(u.AgentMessageChunk.MessageId), false, true
	case u.AgentThoughtChunk != nil && u.AgentThoughtChunk.Content.Text != nil:
		return u.AgentThoughtChunk.Content.Text.Text, (*string)(u.AgentThoughtChunk.MessageId), true, true
	default:
		return "", nil, false, false
	}
}
