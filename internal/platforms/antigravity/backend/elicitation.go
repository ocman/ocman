package backend

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
)

// skipLabel is the option that leaves an optional closed form field unset.
const skipLabel = "Leave unset"

type formField struct {
	key, title, description string
	choices                 map[string]any
	labels                  []string
	skip                    string // option leaving an optional closed field unset
	required                bool
}

// skipOption names the skip option with a label no choice of f carries.
func skipOption(f formField) string {
	label := skipLabel
	for n := 2; ; n++ {
		if _, taken := f.choices[label]; !taken {
			return label
		}
		label = fmt.Sprintf("%s (%d)", skipLabel, n)
	}
}

func formFields(schema acp.UnstableElicitationSchema) ([]formField, error) {
	if len(schema.Properties) == 0 || len(schema.Properties) > 20 {
		return nil, platforms.ErrUnsupported
	}
	keys := make([]string, 0, len(schema.Properties))
	for key := range schema.Properties {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	required := map[string]bool{}
	for _, key := range schema.Required {
		if _, ok := schema.Properties[key]; !ok {
			return nil, platforms.ErrUnsupported
		}
		required[key] = true
	}
	fields := make([]formField, 0, len(keys))
	for _, key := range keys {
		raw, err := json.Marshal(schema.Properties[key])
		if err != nil {
			return nil, err
		}
		var property struct {
			Type, Title, Description string
			Enum                     []string
			OneOf                    []struct{ Const, Title string }
		}
		var constraints map[string]json.RawMessage
		if json.Unmarshal(raw, &property) != nil || json.Unmarshal(raw, &constraints) != nil {
			return nil, platforms.ErrUnsupported
		}
		for name := range constraints {
			switch name {
			case "type", "title", "description", "enum", "oneOf", "default":
			default:
				return nil, platforms.ErrUnsupported // no constrained or secret values
			}
		}
		f := formField{key: key, title: property.Title, description: property.Description, required: required[key], choices: map[string]any{}}
		if f.title == "" {
			f.title = key
		}
		switch property.Type {
		case "boolean":
			if len(property.Enum)+len(property.OneOf) != 0 {
				return nil, platforms.ErrUnsupported
			}
			f.labels, f.choices = []string{"true", "false"}, map[string]any{"true": true, "false": false}
		case "string":
			if len(property.Enum) != 0 && len(property.OneOf) != 0 {
				return nil, platforms.ErrUnsupported
			}
			for _, v := range property.Enum {
				f.labels = append(f.labels, v)
				f.choices[v] = v
			}
			for _, v := range property.OneOf {
				label := v.Title
				if label == "" {
					label = v.Const
				}
				f.labels = append(f.labels, label)
				f.choices[label] = v.Const
			}
			if len(f.labels) != len(f.choices) {
				return nil, platforms.ErrUnsupported
			}
		default:
			return nil, platforms.ErrUnsupported
		}
		if !f.required && len(f.choices) != 0 {
			f.skip = skipOption(f)
		}
		fields = append(fields, f)
	}
	return fields, nil
}

func (b *backend) elicit(ctx context.Context, s *session, req acpexec.ElicitationRequest) (acp.UnstableCreateElicitationResponse, error) {
	cancelled := acp.UnstableCreateElicitationResponse{Cancel: &acp.UnstableCreateElicitationCancel{Action: "cancel"}}
	if req.Form == nil {
		return cancelled, nil
	}
	fields, err := formFields(req.Form.RequestedSchema)
	if err != nil {
		return cancelled, nil
	}
	questions := make([]map[string]any, 0, len(fields))
	for _, field := range fields {
		options := make([]map[string]string, 0, len(field.labels)+1)
		for _, label := range field.labels {
			options = append(options, map[string]string{"label": label, "description": ""})
		}
		// Answering every question is required, so optional closed fields
		// offer an explicit way to leave them unset. Only open fields take free
		// text, which is never read as omission: they are left unset only by an
		// empty answer.
		open := len(options) == 0
		if field.skip != "" {
			options = append(options, map[string]string{"label": field.skip, "description": "Leave this field unset"})
		}
		questions = append(questions, map[string]any{"question": formQuestion(req.Form.Message, field), "header": field.title,
			"options": options, "multiple": false, "custom": open})
	}
	p := &interaction{kind: "question", props: map[string]any{"questions": questions, "tool": map[string]any{"callID": req.ToolCallID}}}
	p.resolve = func(decision string, answers [][]string) (any, error) {
		if decision == "reject" {
			return acp.UnstableCreateElicitationResponse{Decline: &acp.UnstableCreateElicitationDecline{Action: "decline"}}, nil
		}
		if len(answers) != len(fields) {
			return nil, badRequest("invalid number of answers")
		}
		content := map[string]any{}
		for i, f := range fields {
			answer := answers[i]
			if !f.required && (len(answer) == 0 || f.skip != "" && len(answer) == 1 && answer[0] == f.skip) {
				continue
			}
			if len(answer) != 1 {
				return nil, badRequest("question needs one answer")
			}
			if len(f.choices) == 0 {
				content[f.key] = answer[0]
				continue
			}
			value, ok := f.choices[answer[0]]
			if !ok {
				return nil, badRequest("answer was not offered")
			}
			content[f.key] = value
		}
		return acp.UnstableCreateElicitationResponse{Accept: &acp.UnstableCreateElicitationAccept{Action: "accept", Content: content}}, nil
	}
	response, err := b.ask(ctx, s, req.SessionID, p)
	if response == nil {
		return cancelled, err
	}
	return response.(acp.UnstableCreateElicitationResponse), err
}

// formQuestion shows the form's message with each field, since the question
// prompt presents fields one at a time.
func formQuestion(message string, f formField) string {
	text := f.title
	if f.description != "" {
		text += ": " + f.description
	}
	if message != "" {
		text = message + "\n\n" + text
	}
	return text
}
