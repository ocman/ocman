package statev2

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestSearchTextExcludesMessagesHiddenFromConversation(t *testing.T) {
	d := openTestDB(t)
	commit(t, d, Batch{
		Session:  Session{Key: Key{"first", "s"}, UpdatedAt: 1},
		Messages: []Message{{ID: "shown", Role: "user", ConversationVisible: true}, {ID: "hidden", Role: "assistant"}},
		Parts:    []Part{{ID: "p1", MessageID: "shown", Kind: "text", Text: "shown needle"}, {ID: "p2", MessageID: "hidden", Kind: "text", Text: "hidden needle"}},
	})
	// "needle" can use the index; "ne" is too short for it.
	for _, query := range []string{"needle", "ne"} {
		got, err := d.SearchText(t.Context(), "owner", query, "", 0, 10, nil)
		if err != nil || len(got) != 1 || got[0].MessageID != "shown" {
			t.Errorf("%q: got %+v, %v; want only the visible message", query, got, err)
		}
	}
}

func TestSearchTextIndexAndScanAgree(t *testing.T) {
	d := openTestDB(t)
	register(t, d, "second") // same owner and platform as "first"
	if err := d.RegisterInstance(t.Context(), Instance{ID: "foreign", OwnerID: "other", Platform: "opencode", SourceKey: "foreign"}); err != nil {
		t.Fatal(err)
	}
	// Session "a" is newest; "b" and "c" tie, so their parts interleave by time.
	for _, s := range []struct {
		instance, id, dir string
		updated           int64
		deleted           bool
	}{
		{"first", "a", "/repo", 30, false},
		{"first", "b", "/other", 20, false},
		{"second", "c", "/repo", 20, false},
		{"first", "gone", "/repo", 40, true},
		{"foreign", "a", "/repo", 50, false},
	} {
		message := func(id, role string, position int64) Message {
			return Message{ID: id, Role: role, Position: position, ConversationVisible: true}
		}
		b := Batch{
			Session: Session{Key: Key{s.instance, s.id}, Directory: s.dir, UpdatedAt: s.updated, SourceDeleted: s.deleted},
			Messages: []Message{message("m1", "user", 1), message("m2", "assistant", 2), message("system", "system", 3),
				message("deleted", "user", 4), message("hidden", "assistant", 5)},
			Parts: []Part{
				{ID: "p1", MessageID: "m1", Kind: "text", CreatedAt: 2, Text: `Needle in "a quoted" phrase, needle* OR (NEAR) -text:x ^y`},
				{ID: "p2", MessageID: "m2", Kind: "text", CreatedAt: 1, Text: "NEEDLE café CAFÉ 日本語テキスト İstanbul \u212Aelvin a\x00after"},
				{ID: "p3", MessageID: "m2", Kind: "tool", CreatedAt: 1, Text: "needle from a tool"},
				{ID: "p4", MessageID: "m2", Kind: "text", CreatedAt: 1, Text: "needle deleted part", SourceDeleted: true},
				{ID: "p5", MessageID: "system", Kind: "text", CreatedAt: 1, Text: "needle from the system"},
				{ID: "p6", MessageID: "deleted", Kind: "text", CreatedAt: 1, Text: "needle deleted message"},
				{ID: "p7", MessageID: "hidden", Kind: "text", CreatedAt: 1, Text: "needle hidden message"},
				{ID: "p8", MessageID: "m2", Kind: "text", CreatedAt: 3, Text: "50% of_needle \uFFFD \\ 'x'"},
				{ID: "p9", MessageID: "m2", Kind: "text", CreatedAt: 4, Text: "a\x00early terminator"},
			},
		}
		b.Messages[3].SourceDeleted = true
		b.Messages[4].ConversationVisible = false
		commit(t, d, b)
	}
	all := []string{"a/p2", "a/p1", "a/p8", "b/p2", "c/p2", "b/p1", "c/p1", "b/p8", "c/p8"}
	p1, p2, p8 := []string{"a/p1", "b/p1", "c/p1"}, []string{"a/p2", "b/p2", "c/p2"}, []string{"a/p8", "b/p8", "c/p8"}
	for _, tc := range []struct {
		name, query, dir string
		since            int64
		limit            int
		within           []SessionRef
		scanOnly         bool
		want             []string
	}{
		{name: "case and order", query: " NeEdLe ", want: all},
		{name: "limit", query: "needle", limit: 4, want: all[:4]},
		{name: "directory", query: "needle", dir: "/other", want: []string{"b/p2", "b/p1", "b/p8"}},
		{name: "since", query: "needle", since: 21, want: all[:3]},
		{name: "within before limit", query: "needle", limit: 2, within: []SessionRef{{"opencode", "c"}, {"claude", "a"}}, want: []string{"c/p2", "c/p1"}},
		{name: "within nothing", query: "needle", within: []SessionRef{}},
		{name: "quotes", query: `"a quoted"`, want: p1},
		{name: "lone quote", query: `in "`, want: p1},
		{name: "operators", query: `needle* or (near) -text:x ^y`, want: p1},
		{name: "OR is literal", query: "needle OR phrase"},
		{name: "LIKE wildcards are literal", query: "50% of_n", want: p8},
		{name: "percent is no wildcard", query: "n%e"},
		{name: "lower-case accent", query: "café", want: p2},
		{name: "upper-case accent", query: "CAFÉ", want: p2},
		{name: "accents do not fold", query: "cafe"},
		{name: "CJK", query: "日本語", want: p2},
		{name: "dotted I does not fold", query: "istanbul"},
		{name: "dotted I", query: "İSTANBUL", want: p2},
		{name: "Kelvin sign does not fold", query: "kelvin"},
		{name: "replacement character", query: "\uFFFD \\", want: p8},
		{name: "noncharacter is not a replacement character", query: "\uFFFE \\"},
		{name: "text after NUL", query: "after", want: p2},
		{name: "text after an early NUL", query: "terminator", want: []string{"a/p9", "b/p9", "c/p9"}},
		{name: "NUL", query: "a\x00a", scanOnly: true, want: p2},
		{name: "longer than the index lookup", query: "needle in \"a quoted\" phrase, needle* or (near)", want: p1},
		{name: "differs after the index lookup", query: "needle in \"a quoted\" phrase, needle* or (far)"},
		{name: "two runes", query: "日本", scanOnly: true, want: p2},
		{name: "one character", query: "*", scanOnly: true, want: p1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			limit := tc.limit
			if limit == 0 {
				limit = 500
			}
			search := func(ready bool) []TextMatch {
				t.Helper()
				if _, err := d.db.Exec(`UPDATE session_search_progress SET done=?`, ready); err != nil {
					t.Fatal(err)
				}
				if indexed := usesTextIndex(t, d, tc.query); indexed != (ready && !tc.scanOnly) {
					t.Fatalf("ready=%t: indexed=%t", ready, indexed)
				}
				got, err := d.SearchText(t.Context(), "owner", tc.query, tc.dir, tc.since, limit, tc.within)
				if err != nil {
					t.Fatal(err)
				}
				return got
			}
			indexed, scanned := search(true), search(false)
			if !slices.Equal(indexed, scanned) {
				t.Errorf("index: %+v\nscan:  %+v", indexed, scanned)
			}
			var got []string
			for _, m := range indexed {
				got = append(got, m.SessionID+"/"+m.PartID)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSearchTextScansForBroadMatches(t *testing.T) {
	d := openTestDB(t)
	b := Batch{Session: Session{Key: Key{"first", "s"}}, Messages: []Message{{ID: "m", Role: "user", ConversationVisible: true}}}
	for i := range textSearchCandidates + 1 {
		text := "broad phrase"
		if i < textSearchCandidates {
			text += " within bounds"
		}
		b.Parts = append(b.Parts, Part{ID: fmt.Sprintf("%05d", i), MessageID: "m", Position: int64(i), Kind: "text", Text: text})
	}
	commit(t, d, b)
	for query, want := range map[string]bool{"broad phrase": false, "within bounds": true} {
		if got := usesTextIndex(t, d, query); got != want {
			t.Errorf("%q: indexed=%t, want %t", query, got, want)
		}
		got, err := d.SearchText(t.Context(), "owner", query, "", 0, 3, nil)
		if err != nil || len(got) != 3 || got[0].PartID != "00000" || got[2].PartID != "00002" {
			t.Errorf("%q: got %+v, %v", query, got, err)
		}
	}
}

func TestSearchTextIndexedPlanStartsFromCandidates(t *testing.T) {
	d := openTestDB(t)
	rows, err := d.db.Query("EXPLAIN QUERY PLAN "+indexedTextSearchSQL, "[]", "owner", 0, "", "", "needle", 0, "[]", 500)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(detail, "SCAN ") && !strings.Contains(detail, "VIRTUAL TABLE") ||
			strings.HasPrefix(detail, "SEARCH p ") && !strings.Contains(detail, "message_id=? AND id=?") {
			t.Errorf("reads more than the candidate parts: %s", detail)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}

func usesTextIndex(t *testing.T, d *DB, query string) bool {
	t.Helper()
	tx, err := d.reader().BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	_, indexed, err := textSearchHits(t.Context(), tx, asciiLower(strings.TrimSpace(query)))
	if err != nil {
		t.Fatal(err)
	}
	return indexed
}
