package sessionhandoff

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/platformtest"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
)

// Match the owner's overlay: failures and approvals have a native lower
// bound, interruptions do not. None of them consume pagination slots.
type ownerHistory struct {
	*platformtest.Fake
	id            string
	clock         int64
	rows, notices []db.Message
}

func (o *ownerHistory) Session(_ context.Context, id string, limit, offset int) (*platforms.SessionDetail, error) {
	if id != o.id {
		return nil, platforms.ErrHistoryUnavailable
	}
	d := &platforms.SessionDetail{Session: &db.Session{ID: id, Directory: "/repo"}, OwnerHistoryAt: o.clock, TotalMessages: len(o.rows)}
	end := max(0, len(o.rows)-offset)
	d.Messages = slices.Clone(o.rows[max(0, end-limit):end])
	for _, n := range o.notices {
		if end != 0 && n.TimeCreated < d.Messages[0].TimeCreated && n.ID != "ocman-interruption-old" {
			continue
		}
		d.Messages = append(d.Messages, n)
		d.Parts = append(d.Parts, db.Part{ID: n.ID + "-part", MessageID: n.ID})
	}
	slices.SortStableFunc(d.Messages, func(a, b db.Message) int { return int(a.TimeCreated - b.TimeCreated) })
	return d, nil
}

func TestUpgradedRemoteNoticePagination(t *testing.T) {
	for _, grow := range []bool{false, true} {
		t.Run(map[bool]string{false: "empty", true: "growth"}[grow], func(t *testing.T) {
			ctx := t.Context()
			path := statetest.Path(t)
			legacy := Schema
			legacy.Migrations = legacy.Migrations[:2]
			store, err := state.Open(path, legacy)
			if err != nil {
				t.Fatal(err)
			}
			_, err = store.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count) VALUES ('a',0,'a','r-host:alpha',0,1),('a',1,'b','r-host:beta',0,NULL)`)
			if err != nil {
				t.Fatal(err)
			}
			store.Close()
			store, err = state.Open(path, Schema)
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			row := func(id string, at int64) db.Message {
				return db.Message{ID: id, TimeCreated: at, Data: json.RawMessage(`{"role":"user"}`)}
			}
			notice := func(id string, at int64) db.Message {
				return db.Message{ID: id, TimeCreated: at, Data: json.RawMessage(`{"role":"notice"}`)}
			}
			a := &ownerHistory{id: "a", clock: 30, rows: []db.Message{row("first", 10)}, notices: []db.Message{notice("ocman-interruption-old", 15)}}
			b := &ownerHistory{id: "b", clock: 300, rows: []db.Message{row("other", 100)}}
			owners := map[platforms.ID]*ownerHistory{"r-host:alpha": a, "r-host:beta": b}
			m := &Module{Deps: Deps{Store: store, Lookup: func(id platforms.ID) (platforms.Platform, bool) { o, ok := owners[id]; return o, ok }, Queued: func(context.Context, string, string) (bool, error) { return false, nil }}}
			resume := func(target string) {
				t.Helper()
				active, err := m.Active(ctx, "a")
				if err != nil {
					t.Fatal(err)
				}
				history, err := m.closed(ctx, "a")
				if err != nil {
					t.Fatal(err)
				}
				next, _, err := m.destination(ctx, owners[platforms.ID(target)], target, "/repo", history)
				if err != nil {
					t.Fatal(err)
				}
				source := owners[platforms.ID(active.Platform)]
				active.FailureEndAt = source.clock
				if err := m.commit(ctx, active, next, len(source.rows)); err != nil {
					t.Fatal(err)
				}
			}
			check := func(limit, offset, total int, want ...string) {
				t.Helper()
				active, err := m.Active(ctx, "a")
				if err != nil {
					t.Fatal(err)
				}
				d, err := owners[platforms.ID(active.Platform)].Session(ctx, active.Binding, limit, offset)
				if err != nil {
					t.Fatal(err)
				}
				if err := m.Merge(ctx, active, d, limit, offset, -1); err != nil {
					t.Fatal(err)
				}
				var ids []string
				for _, msg := range d.Messages {
					ids = append(ids, msg.ID)
				}
				for _, part := range d.Parts {
					if !slices.Contains(ids, part.MessageID) {
						t.Errorf("orphan part %s", part.ID)
					}
				}
				if !slices.Equal(ids, want) || d.TotalMessages != total || len(d.Parts) != len(want)-min(limit, total-offset) {
					t.Errorf("limit %d offset %d: got %v total %d parts %d, want %v total %d", limit, offset, ids, d.TotalMessages, len(d.Parts), want, total)
				}
			}
			resume("r-host:alpha")
			a.notices = append(a.notices, notice("ocman-failure-early", 40))
			a.clock = 90
			check(1, 0, 2, "segment1_other", "ocman-failure-early")
			check(2, 1, 2, "segment0_first", "segment0_ocman-interruption-old")
			if grow {
				a.rows = append(a.rows, row("later", 50), row("last", 70))
				a.notices = append(a.notices, notice("ocman-notice-yes", 60), notice("ocman-failure-last", 80))
				check(1, 0, 4, "last", "ocman-failure-last")
				check(1, 1, 4, "ocman-failure-early", "later", "ocman-notice-yes")
				check(5, 0, 4, "segment0_first", "segment0_ocman-interruption-old", "segment1_other", "ocman-failure-early", "later", "ocman-notice-yes", "last", "ocman-failure-last")
			}
			resume("r-host:beta")
			b.rows = append(b.rows, row("new", 400))
			if grow {
				check(1, 2, 5, "segment2_ocman-failure-early", "segment2_later", "segment2_ocman-notice-yes")
				check(1, 4, 5, "segment0_first", "segment0_ocman-interruption-old")
			} else {
				check(1, 0, 3, "new")
				check(1, 1, 3, "segment1_other", "segment2_ocman-failure-early")
				check(3, 0, 3, "segment0_first", "segment0_ocman-interruption-old", "segment1_other", "segment2_ocman-failure-early", "new")
			}
		})
	}
}

func TestNoticeReadAfterOwnerGrowth(t *testing.T) {
	ctx := t.Context()
	owner := &ownerHistory{id: "a", rows: []db.Message{{ID: "first", TimeCreated: 20}, {ID: "new", TimeCreated: 30}}, notices: []db.Message{{ID: "early", TimeCreated: 10, Data: json.RawMessage(`{"role":"notice"}`)}}}
	m := &Module{Deps: Deps{Store: statetest.Open(t, Schema), Lookup: func(platforms.ID) (platforms.Platform, bool) { return owner, true }}}
	d := &platforms.SessionDetail{Messages: slices.Clone(owner.rows[:1]), TotalMessages: 1}
	if err := m.Merge(ctx, Segment{Root: "a", Binding: "a", Platform: "r-host:alpha"}, d, 1, 0, -1); err != nil {
		t.Fatal(err)
	}
	if d.TotalMessages != 1 || len(d.Messages) != 2 || d.Messages[0].ID != "early" || d.Messages[1].ID != "first" {
		t.Fatalf("original page lost: %+v", d)
	}
}

func TestNoticeOnlyOutageDoesNotBlockHistoryOrBrief(t *testing.T) {
	ctx := t.Context()
	store := statetest.Open(t, Schema)
	_, err := store.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count) VALUES ('a',0,'a','first',0,1),('a',1,'b','r-host:empty',0,0),('a',2,'c','last',0,NULL)`)
	if err != nil {
		t.Fatal(err)
	}
	first := &historyFake{texts: []string{"original request"}}
	last := &historyFake{texts: []string{"new request"}}
	missing := &ownerHistory{id: "unavailable"}
	m := &Module{Deps: Deps{Store: store, Lookup: func(id platforms.ID) (platforms.Platform, bool) {
		switch id {
		case "first":
			return first, true
		case "last":
			return last, true
		}
		return missing, true
	}}}
	a, err := m.Active(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	for _, offset := range []int{0, 1} {
		d, _ := last.Session(ctx, "c", 2, offset)
		if err := m.Merge(ctx, a, d, 2, offset, -1); err != nil || d.HistoryRetryOffset != nil || len(d.Messages) != 2-offset {
			t.Errorf("offset %d: %+v %v", offset, d, err)
		}
	}
	d, _ := last.Session(ctx, "c", historyWindow, 0)
	if _, err := m.prepareBrief(ctx, last, a, d, -1, platforms.HandoffCapabilities{}, nil); err != nil {
		t.Fatal(err)
	}
}
