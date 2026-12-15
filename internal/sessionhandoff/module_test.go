package sessionhandoff

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/platformtest"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
)

type historyFake struct {
	*platformtest.Fake
	texts  []string
	status db.SessionStatus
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
	m := &Module{Deps: Deps{Store: store, Lookup: func(id platforms.ID) (platforms.Platform, bool) { p, ok := adapters[id]; return p, ok }, Queued: func(context.Context, string, string) (bool, error) { return false, nil }, Create: func(_ http.ResponseWriter, _ *http.Request, p string, req platforms.CreateSessionRequest) (*platforms.CreateSessionResponse, error) {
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
		r := httptest.NewRequest(http.MethodPost, "/?platform="+p, strings.NewReader(`{"platform":"`+target+`"}`)).WithContext(WithSegment(ctx, s))
		r.SetPathValue("id", id)
		w := httptest.NewRecorder()
		m.switchPlatform(w, r)
		if w.Code != want {
			t.Fatalf("switch: %d %s", w.Code, w.Body.String())
		}
	}
	change("r-peer:future", 400)
	change("future", 409)
	a.status = db.StatusLimited
	change("future", 503)
	if active().Root != "" {
		t.Fatal("failed switch published")
	}
	fail = false
	change("future", 200)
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
	if err := m.Delivered(ctx, s); err != nil || active().Pending != "" {
		t.Fatal(err)
	}
	change("codex", 200)
	s = active()
	if creates != 1 || s.Binding != root || strings.Contains(s.Pending, "second") || !strings.Contains(s.Pending, "third") {
		t.Fatal(s)
	}
	a.texts = append(a.texts, s.Pending+"fourth")
	if err := m.Delivered(ctx, s); err != nil {
		t.Fatal(err)
	}
	for offset, want := range []string{"fourth", "third", "second", "first"} {
		d, _ := a.Session(ctx, root, 1, offset)
		if err := m.Merge(ctx, s, d, 1, offset, -1); err != nil {
			t.Fatal(err)
		}
		if d.TotalMessages != 4 || len(d.Parts) != 1 || !strings.Contains(string(d.Parts[0].Data), want) || strings.Contains(string(d.Parts[0].Data), "Ocman conversation") {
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
}
