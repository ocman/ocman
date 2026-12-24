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

func TestBriefWindowAdvances(t *testing.T) {
	source := &historyFake{}
	for i := range historyWindow {
		source.texts = append(source.texts, fmt.Sprintf("task %03d", i))
	}
	before, _ := source.Session(t.Context(), switchRoot, historyWindow, 0)
	refresh, err := (&Module{}).prepareBrief(t.Context(), source, Segment{Binding: switchRoot}, before, -1, platforms.TextHandoff(false, 64000), nil)
	if err != nil {
		t.Fatal(err)
	}
	source.texts = append(source.texts, "task 100")
	after, _ := source.Session(t.Context(), switchRoot, historyWindow, 0)
	got := refresh(after)
	if strings.Count(got, "task ") != 101 || !strings.Contains(got, "task 000") || strings.Contains(got, "omitted") {
		t.Fatalf("retained %d tasks", strings.Count(got, "task "))
	}
}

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

func TestBriefPagesPastFailureNotice(t *testing.T) {
	source := &historyFake{notice: true, texts: []string{"original request"}}
	for i := range historyWindow {
		source.texts = append(source.texts, fmt.Sprintf("reply %03d", i))
	}
	d, _ := source.Session(t.Context(), switchRoot, historyWindow, 0)
	brief, err := (&Module{}).prepareBrief(t.Context(), source, Segment{Binding: switchRoot}, d, -1, platforms.TextHandoff(false, 64000), nil)
	if err != nil {
		t.Fatal(err)
	}
	latest, _ := source.Session(t.Context(), switchRoot, historyWindow, 0)
	for _, text := range []string{brief(nil), brief(latest)} {
		if !strings.Contains(text, "original request") || strings.Count(text, "reply ") != historyWindow {
			t.Fatal("handoff lost native history after a failure notice")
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
	items := []historyItem{{Role: "user", Text: text}, {Role: "assistant", Text: "middle"}, {Role: "user", Text: text}}
	brief := renderBrief(items, 512, []string{"note"})
	if !utf8.ValidString(brief) || strings.ContainsRune(brief, utf8.RuneError) || len(brief) > 512 || strings.Count(brief, "[excerpt]") != 2 || strings.Count(brief, "start") != 2 || strings.Count(brief, "end") != 2 {
		t.Fatal(brief)
	}
}
