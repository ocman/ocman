package providersupervisor

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/providerprotocol"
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
			event, ok := partDelta(tt.published, tt.next)
			if ok != (tt.want != "") || string(event.Properties) != tt.want {
				t.Fatalf("partDelta = %s, %v; want %q", event.Properties, ok, tt.want)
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

// A part that no longer fits one frame is refused instead of growing through
// deltas into a snapshot no browser could read.
func TestPublishPartRefusesAPartNoSnapshotCanDeliver(t *testing.T) {
	s, err := New(t.TempDir(), Backend{})
	if err != nil {
		t.Fatal(err)
	}
	version := func(size int) map[string]any {
		return map[string]any{"id": "p", "messageID": "m", "sessionID": "s", "type": "text", "text": strings.Repeat("x", size)}
	}
	publish := func(published, next map[string]any) (delta bool, err error) {
		data, _ := json.Marshal(map[string]any{"part": next})
		err = s.PublishPart(providerprotocol.Event{Type: "message.part.updated", Properties: data}, next,
			func() map[string]any { return published }, func(d bool) { delta = d })
		return delta, err
	}
	fits := version(providerprotocol.MaxEventBytes - 2048)
	if delta, err := publish(version(10), fits); err != nil || !delta {
		t.Fatalf("part that fits: delta=%v err=%v", delta, err)
	}
	if delta, err := publish(fits, version(providerprotocol.MaxEventBytes)); err == nil || delta {
		t.Fatalf("oversized part: delta=%v err=%v", delta, err)
	}
}
