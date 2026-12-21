package sessionhandoff

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/platformtest"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
)

func (f *historyFake) Capabilities() platforms.Capabilities {
	caps := f.Fake.Capabilities()
	caps.Handoff = platforms.TextHandoff(true, 64000)
	return caps
}

type historyFake struct {
	*platformtest.Fake
	texts  []string
	status db.SessionStatus
	notice bool
}

func (f *historyFake) Session(_ context.Context, id string, limit, offset int) (*platforms.SessionDetail, error) {
	d := &platforms.SessionDetail{Session: &db.Session{ID: id, Directory: "/checkout", Status: f.status}, TotalMessages: len(f.texts)}
	end := max(0, len(f.texts)-offset)
	for i := max(0, end-limit); i < end; i++ {
		key := fmt.Sprint(i)
		data, _ := json.Marshal(map[string]string{"type": "text", "text": f.texts[i]})
		d.Messages = append(d.Messages, db.Message{ID: key, SessionID: id, Data: json.RawMessage(`{"role":"user"}`)})
		d.Parts = append(d.Parts, db.Part{ID: key, MessageID: key, SessionID: id, Data: data})
	}
	if f.notice && offset == 0 {
		d.Messages = append(d.Messages, db.Message{ID: "failed", SessionID: id, Data: json.RawMessage(`{"role":"notice"}`)})
		d.Parts = append(d.Parts, db.Part{ID: "failed-part", MessageID: "failed", SessionID: id, Data: json.RawMessage(`{"type":"turn-failure","text":"failed"}`)})
	}
	return d, nil
}

func TestSwitchRoundTrip(t *testing.T) {
	const root = "ocm_00000000-0000-4000-8000-000000000001"
	const child = "ocm_00000000-0000-4000-8000-000000000002"
	ctx := t.Context()
	path := statetest.Path(t)
	store, err := state.Open(path, Schema)
	if err != nil {
		t.Fatal(err)
	}
	fake := func() *historyFake {
		return &historyFake{Fake: &platformtest.Fake{Caps: platforms.Capabilities{Composer: true}}}
	}
	a, b := fake(), fake()
	a.texts = []string{"first", "second"}
	a.status = db.StatusBusy
	adapters := map[platforms.ID]platforms.Platform{"codex": a, "future": b}
	creates := 0
	fail := true
	m := &Module{Deps: Deps{Store: store, Sessions: &mutator{}, Lookup: func(id platforms.ID) (platforms.Platform, bool) { p, ok := adapters[id]; return p, ok }, Queued: func(context.Context, string, string) (bool, error) { return false, nil }, Create: func(_ http.ResponseWriter, _ *http.Request, p string, req platforms.CreateSessionRequest) (*platforms.CreateSessionResponse, error) {
		if fail {
			return nil, platforms.ErrPlatformUnreachable
		}
		creates++
		if req.Directory != "/checkout" || p != "future" {
			t.Fatal(req, p)
		}
		return &platforms.CreateSessionResponse{ID: child}, nil
	}}}
	active := func() Segment {
		s, err := m.Active(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	change := func(target string, want int) {
		t.Helper()
		s := active()
		id, p := s.Binding, s.Platform
		if id == "" {
			id, p = root, "codex"
		}
		w := switchOn(m, WithSegment(ctx, s), p, id, target, "")
		if w.Code != want {
			t.Fatalf("switch: %d %s", w.Code, w.Body.String())
		}
	}
	change("r-peer:future", 400)
	// The platform cannot stop its running turn, so the switch refuses.
	change("future", 409)
	a.status = db.StatusLimited
	change("future", 503)
	if active().Root != "" {
		t.Fatal("failed switch published")
	}
	var moved []string
	m.Switched = func(_ context.Context, r, p, binding string) {
		moved = append(moved, fmt.Sprint(r, p, binding))
	}
	fail = false
	change("future", 200)
	if want := fmt.Sprint(root, "future", child); len(moved) != 1 || moved[0] != want {
		t.Fatalf("switch not announced: %q", moved)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	m.Store, err = state.Open(path, Schema)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Store.Close()
	s := active()
	if s.Binding != child || !strings.Contains(s.Pending, "second") {
		t.Fatal(s)
	}
	rows, err := m.Project(ctx, []db.Session{{ID: root}, {ID: child, Platform: "future"}})
	if err != nil || len(rows) != 1 || rows[0].ID != root || rows[0].Platform != "future" {
		t.Fatal(rows, err)
	}
	b.texts = []string{s.Pending + "third"}
	if err := m.Delivered(ctx, s, b.texts[0]); err != nil || active().Pending != "" {
		t.Fatal(err)
	}
	change("codex", 200)
	s = active()
	// The frontend renders the delivered envelope; a later brief must not nest it.
	if creates != 1 || s.Binding != root || strings.Contains(s.Pending, "second") || !strings.Contains(s.Pending, "third") || strings.Count(s.Pending, "Ocman conversation") != 1 {
		t.Fatal(s)
	}
	a.texts = append(a.texts, s.Pending+"fourth")
	if err := m.Delivered(ctx, s, a.texts[2]); err != nil {
		t.Fatal(err)
	}
	for offset, want := range []string{"fourth", "third", "second", "first"} {
		d, _ := a.Session(ctx, root, 1, offset)
		if err := m.Merge(ctx, s, d, 1, offset, -1); err != nil {
			t.Fatal(err)
		}
		if d.TotalMessages != 4 || len(d.Parts) != 1 || !strings.Contains(string(d.Parts[0].Data), want) {
			t.Fatalf("offset %d: %+v", offset, d)
		}
	}
	change("future", 200)
	if s := active(); !strings.Contains(s.Pending, "fourth") || strings.Contains(s.Pending, "third") {
		t.Fatal(s)
	}
	change("codex", 200)
	change("future", 200)
	if !strings.Contains(active().Pending, "fourth") {
		t.Fatal("undelivered history lost after two switches")
	}
	delete(adapters, "codex")
	d, _ := b.Session(ctx, child, 10, 0)
	if err := m.Merge(ctx, active(), d, 10, 0, -1); err != nil || d.Session.ID != root {
		t.Fatal("retired adapter prevented browsing", err)
	}
}

func TestQuotedEnvelopeIsUserContent(t *testing.T) {
	f := historyFake{texts: []string{prefix + "quoted material" + separator + "question"}}
	d, _ := f.Session(t.Context(), "x", 1, 0)
	if !strings.Contains(renderBrief(historyItems(d), 64000, nil), "quoted material") {
		t.Fatal("quoted material lost")
	}
}

func TestMergeMarksHandoffWhenLiveMessagesExtendStoredPage(t *testing.T) {
	ctx := t.Context()
	m := &Module{Deps: Deps{Store: statetest.Open(t, Schema)}}
	brief := prefix + `["user","earlier question"]` + separator
	next := Segment{Binding: "destination", Platform: "target", Pending: brief}
	if err := m.commit(ctx, Segment{Root: "root", Binding: "root", Platform: "source"}, next, 0); err != nil {
		t.Fatal(err)
	}
	a, err := m.Active(ctx, "root")
	if err != nil {
		t.Fatal(err)
	}
	// Record the actual delivery, then mimic Compose adding a live row without
	// consuming a stored pagination slot.
	text := brief + "continue here"
	if err := m.Delivered(ctx, a, text); err != nil {
		t.Fatal(err)
	}
	a, err = m.Active(ctx, "root")
	if err != nil {
		t.Fatal(err)
	}
	f := historyFake{texts: []string{text, "later"}}
	d, _ := f.Session(ctx, a.Binding, 2, 0)
	d.TotalMessages = 1
	if err := m.Merge(ctx, a, d, 2, 0, -1); err != nil {
		t.Fatal(err)
	}
	if !d.Messages[0].Handoff || d.Messages[1].Handoff {
		t.Fatal("expected the delivered brief, but not the live follow-up, to be marked as handoff")
	}
}

func TestProjectKeepsChildrenOfEveryBinding(t *testing.T) {
	const root = "ocm_00000000-0000-4000-8000-000000000001"
	const first = "ocm_00000000-0000-4000-8000-000000000002"
	const second = "ocm_00000000-0000-4000-8000-000000000003"
	ctx := t.Context()
	store, err := state.Open(statetest.Path(t), Schema)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	m := &Module{Deps: Deps{Store: store}}
	if err := m.commit(ctx, Segment{Root: root, Binding: root, Platform: "codex"}, Segment{Binding: first, Platform: "claude"}, 2); err != nil {
		t.Fatal(err)
	}
	a, err := m.Active(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.commit(ctx, a, Segment{Binding: second, Platform: "future"}, 4); err != nil {
		t.Fatal(err)
	}
	rows, err := m.Project(ctx, []db.Session{
		{ID: root}, {ID: first}, {ID: second},
		{ID: "before", ParentID: root}, {ID: "during", ParentID: first}, {ID: "after", ParentID: second}, {ID: "other", ParentID: "elsewhere"},
		{ID: "launched", Creator: &db.SessionCreator{Platform: "claude", SessionID: first}},
	})
	if err != nil {
		t.Fatal(err)
	}
	parents := map[string]string{}
	for _, row := range rows {
		parents[row.ID] = row.ParentID
		if row.Creator != nil {
			parents[row.ID] = "creator:" + row.Creator.Platform + ":" + row.Creator.SessionID
		}
	}
	want := map[string]string{root: "", "before": root, "during": root, "after": root, "other": "elsewhere", "launched": "creator:future:" + root}
	if fmt.Sprint(parents) != fmt.Sprint(want) {
		t.Fatalf("parents = %v, want %v", parents, want)
	}

	a, _ = m.Active(ctx, root)
	d := &platforms.SessionDetail{Session: &db.Session{ID: second}, SessionTree: []db.Session{{ID: second}, {ID: "after", ParentID: second}}}
	if err := m.Merge(ctx, a, d, 0, 0, a.Seq); err != nil {
		t.Fatal(err)
	}
	if d.SessionTree[0].ID != root || d.SessionTree[1].ParentID != root {
		t.Fatalf("tree = %+v", d.SessionTree)
	}

	// Opening a child links back to the conversation, not a hidden execution.
	creator := &db.SessionCreator{Platform: "claude", SessionID: first}
	d = &platforms.SessionDetail{Session: &db.Session{ID: "during", ParentID: first, Creator: creator}, Creator: creator, SessionTree: []db.Session{{ID: first}, {ID: "during", ParentID: first}}}
	if err := m.ProjectDetail(ctx, d); err != nil {
		t.Fatal(err)
	}
	if d.Session.ParentID != root || len(d.SessionTree) != 1 || d.SessionTree[0].ParentID != root {
		t.Fatalf("child detail = %+v %+v", d.Session, d.SessionTree)
	}
	if d.Creator == nil || d.Creator.SessionID != root || d.Creator.Platform != "future" {
		t.Fatalf("detail creator = %+v, want %q on future", d.Creator, root)
	}
}

// A blank send must not become a brief-only turn that consumes the context.
func TestEnrichRequiresContent(t *testing.T) {
	a := Segment{Binding: "b", Pending: "brief\n"}
	for _, tc := range []struct {
		name, binding, message string
		images                 int
		want                   string
		ok                     bool
	}{
		{"text", "b", "hi", 0, "brief\nhi", true},
		{"images only", "b", "", 1, "brief\n", true},
		{"blank", "b", "  \n", 0, "  \n", false},
		{"other binding", "c", "hi", 0, "hi", false},
	} {
		if got, ok := a.Enrich(tc.binding, tc.message, tc.images); got != tc.want || ok != tc.ok {
			t.Errorf("%s: Enrich = %q, %v", tc.name, got, ok)
		}
	}
	if got, ok := (Segment{Binding: "b"}).Enrich("b", "hi", 0); got != "hi" || ok {
		t.Errorf("delivered context reattached: %q %v", got, ok)
	}
}

type brokenFake struct{ *platformtest.Fake }

func (brokenFake) Session(context.Context, string, int, int) (*platforms.SessionDetail, error) {
	return nil, platforms.ErrPlatformUnreachable
}

// Earlier segments are retained history: a disabled local platform still reads
// from the store. A partial cold read must not shift older page offsets.
func TestMergeReadsRetainedHistoryAndFailsUnreadableSegments(t *testing.T) {
	const root = "ocm_00000000-0000-4000-8000-000000000001"
	const broken = "ocm_00000000-0000-4000-8000-000000000002"
	const live = "ocm_00000000-0000-4000-8000-000000000003"
	ctx := t.Context()
	store, err := state.Open(statetest.Path(t), Schema)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	current := &historyFake{texts: []string{"now"}}
	middle := &historyFake{texts: []string{"middle"}}
	adapters := map[platforms.ID]platforms.Platform{"broken": middle, "live": current}
	retained := &historyFake{texts: []string{"first", "second"}}
	m := &Module{Deps: Deps{Store: store, Lookup: func(id platforms.ID) (platforms.Platform, bool) { p, ok := adapters[id]; return p, ok },
		Retained: func(ctx context.Context, platform, id string, limit, offset int) (*platforms.SessionDetail, error) {
			if platform != "disabled" || id != root {
				t.Fatalf("retained read %s %s", platform, id)
			}
			return retained.Session(ctx, id, limit, offset)
		}}}
	if err := m.commit(ctx, Segment{Root: root, Binding: root, Platform: "disabled"}, Segment{Binding: broken, Platform: "broken"}, 2); err != nil {
		t.Fatal(err)
	}
	a, _ := m.Active(ctx, root)
	if err := m.commit(ctx, a, Segment{Binding: live, Platform: "live"}, 1); err != nil {
		t.Fatal(err)
	}
	a, _ = m.Active(ctx, root)
	page := func(limit, offset int) ([]string, int, error) {
		d, _ := current.Session(ctx, live, limit, offset)
		err := m.Merge(ctx, a, d, limit, offset, -1)
		var got []string
		for _, p := range d.Parts {
			var part struct{ Text string }
			_ = json.Unmarshal(p.Data, &part)
			got = append(got, part.Text)
		}
		return got, d.TotalMessages, err
	}
	// A replacement transcript may be shorter than its recorded end. The
	// first read must still return the live conversation and a stable offset.
	middle.texts = nil
	cold, _ := current.Session(ctx, live, 30, 0)
	if err := m.Merge(ctx, a, cold, 30, 0, -1); err != nil {
		t.Fatalf("cold open lost active detail: %v", err)
	}
	if cold.Session.ID != root || len(cold.Messages) != 1 || cold.TotalMessages != 4 || cold.HistoryRetryOffset == nil || *cold.HistoryRetryOffset != 1 {
		t.Fatalf("partial detail: %+v", cold)
	}
	middle.texts = []string{"middle"}
	if got, total, err := page(30, *cold.HistoryRetryOffset); err != nil || fmt.Sprint(got) != "[first second middle]" || total != 4 {
		t.Fatalf("retry: %q total %d %v", got, total, err)
	}
	got, total, err := page(10, 0)
	if err != nil || fmt.Sprint(got) != "[first second middle now]" || total != 4 {
		t.Fatalf("merged %q total %d %v", got, total, err)
	}
	middle.notice = true
	if got, total, err := page(1, 1); err != nil || fmt.Sprint(got) != "[middle failed]" || total != 4 {
		t.Fatalf("closed owner page with a failure notice: %q total %d %v", got, total, err)
	}
	middle.notice = false
	adapters["broken"] = brokenFake{&platformtest.Fake{}}
	// Pages that skip the unreadable segment keep their offsets.
	for offset, want := range []string{"[now]", "", "[second]", "[first]"} {
		got, total, err := page(1, offset)
		if want == "" {
			if err == nil {
				t.Fatalf("offset %d: unreadable segment served %q", offset, got)
			}
			continue
		}
		if err != nil || fmt.Sprint(got) != want || total != 4 {
			t.Fatalf("offset %d: %q total %d %v", offset, got, total, err)
		}
	}
}

func TestClosedHistoryKeepsOnlyFailuresBeforeResumedNativeHistory(t *testing.T) {
	makeMsg := func(id, role string, at int64) db.Message {
		return db.Message{ID: id, TimeCreated: at, Data: json.RawMessage(fmt.Sprintf(`{"role":%q}`, role))}
	}
	read := func(_ context.Context, _ string, limit, offset int) (*platforms.SessionDetail, error) {
		if limit != 1 {
			t.Fatalf("unexpected page size: %d", limit)
		}
		if offset == 0 {
			return &platforms.SessionDetail{TotalMessages: 2, Messages: []db.Message{makeMsg("resumed-prompt", "user", 30), makeMsg("resumed-error", "notice", 40)}}, nil
		}
		return &platforms.SessionDetail{TotalMessages: 2,
			Messages: []db.Message{makeMsg("original-prompt", "user", 10), makeMsg("original-error", "notice", 20), makeMsg("resumed-error", "notice", 40)},
			Parts:    []db.Part{{MessageID: "original-error"}, {MessageID: "resumed-error"}},
		}, nil
	}
	s := Segment{Binding: "remote", End: sql.NullInt64{Int64: 1, Valid: true}}
	a := Segment{Binding: "remote", Start: 1}
	page, err := (&Module{}).segmentPage(t.Context(), a, s, read, 1, 1, 0, true)
	if err != nil || len(page.Messages) != 2 || page.Messages[1].ID != "original-error" || len(page.Parts) != 1 || page.Parts[0].MessageID != "original-error" {
		t.Fatalf("closed history included a resumed failure or lost its own: %+v %v", page, err)
	}
}

func TestMergeSeparatesFailureNoticesBeforeResumedNativeHistoryGrows(t *testing.T) {
	const root = "ocm_00000000-0000-4000-8000-000000000001"
	const other = "ocm_00000000-0000-4000-8000-000000000002"
	store, err := state.Open(statetest.Path(t), Schema)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	msg := func(id, role string, at int64) db.Message {
		return db.Message{ID: id, TimeCreated: at, Data: json.RawMessage(fmt.Sprintf(`{"role":%q}`, role))}
	}
	read := &noticeHistoryFake{Fake: &platformtest.Fake{}, detail: func(offset int) *platforms.SessionDetail {
		d := &platforms.SessionDetail{TotalMessages: 1}
		if offset == 0 {
			d.Messages = append(d.Messages, msg("prompt", "user", 10))
		}
		d.Messages = append(d.Messages, msg("ocman-failure-closed-error", "notice", 20), msg("ocman-failure-resumed-error", "notice", 40))
		return d
	}}
	m := &Module{Deps: Deps{Store: store, Lookup: func(id platforms.ID) (platforms.Platform, bool) {
		if id == "remote" {
			return read, true
		}
		return &historyFake{texts: []string{"other turn"}}, true
	}}}
	ctx := t.Context()
	first := Segment{Root: root, Binding: root, Platform: "remote", FailureEndAt: 30}
	if err := m.commit(ctx, first, Segment{Binding: other, Platform: "other"}, 1); err != nil {
		t.Fatal(err)
	}
	a, _ := m.Active(ctx, root)
	if err := m.commit(ctx, a, Segment{Binding: root, Platform: "remote", Start: 1, FailureStartAt: 30}, 1); err != nil {
		t.Fatal(err)
	}
	a, _ = m.Active(ctx, root)
	for _, offset := range []int{0, 1} {
		page := read.detail(offset)
		if err := m.Merge(ctx, a, page, 2, offset, -1); err != nil {
			t.Fatal(err)
		}
		closed, resumed := 0, 0
		for _, row := range page.Messages {
			if strings.HasSuffix(row.ID, "closed-error") {
				closed++
			}
			if strings.HasSuffix(row.ID, "resumed-error") {
				if row.ID != "ocman-failure-resumed-error" {
					t.Fatal("resumed failure was projected into a closed segment")
				}
				resumed++
			}
		}
		if resumed != 1-offset || closed != 1 {
			t.Fatalf("offset: %d closed: %d resumed: %d", offset, closed, resumed)
		}
	}
}

type noticeHistoryFake struct {
	*platformtest.Fake
	detail func(int) *platforms.SessionDetail
}

func (p *noticeHistoryFake) Session(_ context.Context, _ string, _, offset int) (*platforms.SessionDetail, error) {
	return p.detail(offset), nil
}

// Switch refusals leave the conversation where it was.
func TestSwitchRefusals(t *testing.T) {
	const root = "ocm_00000000-0000-4000-8000-000000000001"
	const child = "ocm_00000000-0000-4000-8000-000000000002"
	for _, tc := range []struct {
		name   string
		target string
		setup  func(m *Module, source, dest *historyFake)
		want   int
	}{
		{"unknown platform", "missing", nil, http.StatusServiceUnavailable},
		{"same platform", "codex", nil, http.StatusOK},
		{"unreadable conversation", "future", func(m *Module, _, _ *historyFake) {
			m.Lookup = func(id platforms.ID) (platforms.Platform, bool) {
				if id == "codex" {
					return brokenFake{&platformtest.Fake{Caps: platforms.Capabilities{Composer: true, Handoff: platforms.TextHandoff(true, 64000)}}}, true
				}
				return &historyFake{Fake: &platformtest.Fake{Caps: platforms.Capabilities{Composer: true}}}, true
			}
		}, http.StatusServiceUnavailable},
		{"creation answered itself", "future", func(m *Module, _, _ *historyFake) {
			m.Create = func(http.ResponseWriter, *http.Request, string, platforms.CreateSessionRequest) (*platforms.CreateSessionResponse, error) {
				return nil, nil
			}
		}, http.StatusOK},
		{"destination reuses the conversation ID", "future", func(m *Module, _, _ *historyFake) {
			m.Create = func(http.ResponseWriter, *http.Request, string, platforms.CreateSessionRequest) (*platforms.CreateSessionResponse, error) {
				return &platforms.CreateSessionResponse{ID: root}, nil
			}
		}, http.StatusConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, err := state.Open(statetest.Path(t), Schema)
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			source := &historyFake{Fake: &platformtest.Fake{Caps: platforms.Capabilities{Composer: true}}, texts: []string{"hello"}}
			dest := &historyFake{Fake: &platformtest.Fake{Caps: platforms.Capabilities{Composer: true}}}
			adapters := map[platforms.ID]platforms.Platform{"codex": source, "future": dest}
			m := &Module{Deps: Deps{Store: store, Sessions: &mutator{}, Lookup: func(id platforms.ID) (platforms.Platform, bool) { p, ok := adapters[id]; return p, ok },
				Queued: func(context.Context, string, string) (bool, error) { return false, nil },
				Create: func(http.ResponseWriter, *http.Request, string, platforms.CreateSessionRequest) (*platforms.CreateSessionResponse, error) {
					return &platforms.CreateSessionResponse{ID: child}, nil
				}}}
			if tc.setup != nil {
				tc.setup(m, source, dest)
			}
			w := switchOn(m, t.Context(), "codex", root, tc.target, "")
			if w.Code != tc.want {
				t.Fatalf("%d %s", w.Code, w.Body.String())
			}
			if a, _ := m.Active(t.Context(), root); a.Root != "" {
				t.Fatal("refused switch committed")
			}
		})
	}
}

type shortFake struct{ *platformtest.Fake }

func (shortFake) Session(_ context.Context, id string, _, _ int) (*platforms.SessionDetail, error) {
	return &platforms.SessionDetail{Session: &db.Session{ID: id}, TotalMessages: 5}, nil
}

// A shrunken earlier segment keeps the current turns readable on the first page
// and marks where retrying starts; older pages and cancelled reads fail.
func TestMergeShortEarlierSegment(t *testing.T) {
	const root = "ocm_00000000-0000-4000-8000-000000000001"
	const live = "ocm_00000000-0000-4000-8000-000000000002"
	store, err := state.Open(statetest.Path(t), Schema)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	current := &historyFake{texts: []string{"now"}}
	adapters := map[platforms.ID]platforms.Platform{"short": shortFake{&platformtest.Fake{}}, "live": current}
	m := &Module{Deps: Deps{Store: store, Lookup: func(id platforms.ID) (platforms.Platform, bool) { p, ok := adapters[id]; return p, ok }}}
	if err := m.commit(t.Context(), Segment{Root: root, Binding: root, Platform: "short"}, Segment{Binding: live, Platform: "live"}, 3); err != nil {
		t.Fatal(err)
	}
	a, _ := m.Active(t.Context(), root)
	d, _ := current.Session(t.Context(), live, 10, 0)
	if err := m.Merge(t.Context(), a, d, 10, 0, -1); err != nil || d.HistoryRetryOffset == nil || *d.HistoryRetryOffset != 1 || len(d.Messages) != 1 || d.TotalMessages != 4 {
		t.Fatalf("first page: %v %+v", err, d)
	}
	d, _ = current.Session(t.Context(), live, 1, 1)
	if err := m.Merge(t.Context(), a, d, 1, 1, -1); err == nil {
		t.Fatal("older page served a short segment")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	d, _ = current.Session(t.Context(), live, 10, 0)
	if err := m.Merge(ctx, a, d, 10, 0, -1); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled read: %v", err)
	}
}
