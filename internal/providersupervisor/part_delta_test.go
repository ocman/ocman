package providersupervisor

import (
	"maps"
	"testing"
)

func TestPartDelta(t *testing.T) {
	base := map[string]any{"id": "p", "messageID": "m", "sessionID": "s", "type": "text", "text": "héllo", "time": map[string]any{"start": int64(1)}}
	with := func(key string, value any) map[string]any {
		part := maps.Clone(base)
		part[key] = value
		return part
	}
	for name, tt := range map[string]struct {
		published, next map[string]any
		want            string
	}{
		"growth":           {base, with("text", "héllo 😀"), `{"delta":" 😀","field":"text","messageID":"m","partID":"p","sessionID":"s"}`},
		"new part":         {nil, base, ""},
		"unchanged":        {base, base, ""},
		"rewritten text":   {base, with("text", "other"), ""},
		"shortened text":   {base, with("text", "hé"), ""},
		"completion time":  {base, with("time", map[string]any{"start": int64(1), "end": int64(2)}), ""},
		"additional field": {base, with("synthetic", true), ""},
	} {
		t.Run(name, func(t *testing.T) {
			event, ok := PartDelta(tt.published, tt.next)
			if ok != (tt.want != "") || string(event.Properties) != tt.want {
				t.Fatalf("PartDelta = %s, %v; want %q", event.Properties, ok, tt.want)
			}
		})
	}
}

func TestStreamedPartIsACopy(t *testing.T) {
	part := map[string]any{"type": "reasoning", "text": "a"}
	copied := StreamedPart(part)
	part["text"] = "ab"
	if copied["text"] != "a" || StreamedPart(map[string]any{"type": "tool"}) != nil {
		t.Fatalf("copy = %v", copied)
	}
}
