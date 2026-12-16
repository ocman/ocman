package sessionhandoff

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

func TestHistoryAcrossPages(t *testing.T) {
	source := &historyFake{}
	for i := range 405 {
		source.texts = append(source.texts, fmt.Sprintf("task %03d", i))
	}
	m := &Module{}
	for _, budget := range []int{512, 64000} {
		d, _ := source.Session(t.Context(), switchRoot, historyWindow, 0)
		prepared, err := m.prepareBrief(t.Context(), source, Segment{Binding: switchRoot}, d, -1, platforms.TextHandoff(false, budget), nil)
		if err != nil {
			t.Fatal(err)
		}
		brief := prepared(nil)
		if err != nil || len(brief) > budget || !strings.Contains(brief, "task 000") || !strings.Contains(brief, "task 404") {
			t.Fatalf("budget %d: %v %s", budget, err, brief)
		}
		if budget == 512 && !strings.Contains(brief, "omitted") {
			t.Fatal("missing omission marker")
		}
		if budget == 64000 && (strings.Count(brief, "task ") != 405 || strings.Contains(brief, "omitted")) {
			t.Fatal("missing history despite available space")
		}
	}
}

func TestHistoryBudgetEscapingAndSensitiveTools(t *testing.T) {
	d := &platforms.SessionDetail{Messages: []db.Message{{ID: "a", Data: json.RawMessage(`{"role":"assistant"}`)}}, Parts: []db.Part{
		{MessageID: "a", Data: json.RawMessage(`{"type":"tool","state":{"status":"completed","output":"secret"}}`)},
		{MessageID: "a", Data: json.RawMessage(`{"type":"reasoning","text":"secret"}`)},
		{MessageID: "a", Data: json.RawMessage(`{"type":"text","synthetic":true,"text":"secret"}`)},
	}}
	if got := renderBrief(historyItems(d), 512, nil); strings.Contains(got, "secret") || !strings.Contains(got, "Tool status: completed") {
		t.Fatal(got)
	}
	text := "start" + strings.Repeat("🔬<&\n", 200) + "end"
	items := []historyItem{{"user", text}, {"assistant", "middle"}, {"user", text}}
	brief := renderBrief(items, 512, []string{"note"})
	if !utf8.ValidString(brief) || strings.ContainsRune(brief, utf8.RuneError) || len(brief) > 512 || strings.Count(brief, "[excerpt]") != 2 || strings.Count(brief, "start") != 2 || strings.Count(brief, "end") != 2 {
		t.Fatal(brief)
	}
}
