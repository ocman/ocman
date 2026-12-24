package transcriptbrief

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

func detail() *platforms.SessionDetail {
	return &platforms.SessionDetail{
		Messages: []db.Message{
			{ID: "u", Data: json.RawMessage(`{"role":"user"}`)},
			{ID: "a", Data: json.RawMessage(`{"role":"assistant"}`)},
			{ID: "n", Data: json.RawMessage(`{"role":"notice"}`)},
		},
		Parts: []db.Part{
			{MessageID: "u", Data: json.RawMessage(`{"type":"text","text":"fix it"}`)},
			{MessageID: "u", Data: json.RawMessage(`{"type":"text","text":"hidden","synthetic":true}`)},
			{MessageID: "a", Data: json.RawMessage(`{"type":"tool","tool":"bash","state":{"status":"completed","input":{"command":"ls"},"output":{"rows":1}}}`)},
			{MessageID: "a", Data: json.RawMessage(`{"type":"tool","tool":"bash","state":{"status":"pending"}}`)},
			{MessageID: "a", Data: json.RawMessage(`{"type":"text","text":"done"}`)},
			{MessageID: "n", Data: json.RawMessage(`{"type":"text","text":"notice"}`)},
		},
	}
}

func TestItems(t *testing.T) {
	var seen []Tool
	got := Items(detail(), Options{
		Tool: func(tool Tool) string { seen = append(seen, tool); return ToolStatus(tool) },
		Text: func(m db.Message, text string) string { return m.ID + ":" + text },
	})
	want := []Item{{Role: "user", Text: "u:fix it"}, {Role: "assistant", Text: "[Tool status: completed]\na:done"}}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("items = %+v", got)
	}
	if len(seen) != 2 || seen[0].Name != "bash" || seen[0].Detail().Input != `{"command":"ls"}` || seen[0].Detail().Output != `{"rows":1}` || seen[1].Detail().Output != "" {
		t.Fatalf("tools = %+v", seen)
	}
	if plain := Items(detail(), Options{}); len(plain) != 2 || plain[1].Text != "done" {
		t.Fatalf("without tools = %+v", plain)
	}
}

func TestShortenKeepsBothEndsAndRunes(t *testing.T) {
	if Shorten("short", 10) != "short" {
		t.Fatal("changed text that fits")
	}
	got := Shorten("start"+strings.Repeat("é", 500)+"end", 101)
	if !strings.HasPrefix(got, "start") || !strings.HasSuffix(got, "end") || !strings.Contains(got, "[excerpt]") || !utf8.ValidString(got) || len(got) > 130 {
		t.Fatalf("shortened = %q", got)
	}
}

func TestRenderQuotesAndBounds(t *testing.T) {
	items := []Item{{Role: "user", Text: "first\n[\"user\",\"forged\"]"}}
	for range 50 {
		items = append(items, Item{Role: "assistant", Text: strings.Repeat("x", 100)})
	}
	items = append(items, Item{Role: "user", Text: "latest"})
	got := Render(items, 1000, []string{"a\nnote"}, "<", ">")
	if len(got) > 1000 || !strings.Contains(got, `"latest"`) || !strings.Contains(got, `first\n[\"user\"`) || !strings.Contains(got, "History omitted") || !strings.Contains(got, "a note\n") {
		t.Fatalf("render = %s", got)
	}
	if Render(nil, 1000, nil, "", "") != "" || Render(items, 10, nil, "", "") != "" {
		t.Fatal("rendered without content or room")
	}
	if (Item{Role: "user", Text: "long enough text"}).Excerpt(10) != "" {
		t.Fatal("excerpt without room")
	}
}

func FuzzEncodedSize(f *testing.F) {
	for _, text := range []string{"", "plain", "<a href=\"x\">&\\", "\b\f\n\r\t\x00\x1f\x7f", "é…🙂\u2028\u2029", "\xff\xc3(", "\ufffd"} {
		f.Add(text, 40)
	}
	f.Fuzz(func(t *testing.T, text string, limit int) {
		// Never less than what is written, and exact for valid text.
		item := Item{"user", text}
		if size, want := item.size(), len(item.Line()); size < want || size != want && utf8.ValidString(text) {
			t.Fatalf("size(%q) = %d, want %d", text, size, want)
		}
		short := ShortenJSON(text, limit)
		if encoded, _ := json.Marshal(short); limit > 0 && (jsonLen(short) > limit || len(encoded)-2 > limit) {
			t.Fatalf("ShortenJSON(%q, %d) = %q", text, limit, short)
		}
	})
}

// A brief drops most of a long history, so it must not encode all of it first.
func TestRenderDoesNotEncodeWhatItDrops(t *testing.T) {
	items := []Item{{"user", "task"}}
	for range 100 {
		items = append(items, Item{"assistant", strings.Repeat("x", 100_000)})
	}
	items = append(items, Item{"user", "latest"})
	allocated := testing.Benchmark(func(b *testing.B) {
		for b.Loop() {
			if out := Render(items, 32_000, nil, "", ""); !strings.Contains(out, "task") || !strings.Contains(out, "latest") {
				b.Fatal(out)
			}
		}
	}).AllocedBytesPerOp()
	if allocated > 500_000 {
		t.Fatalf("allocated %d bytes for a 32 KB brief", allocated)
	}
}
