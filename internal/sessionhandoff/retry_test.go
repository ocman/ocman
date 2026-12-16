package sessionhandoff

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

type retryQueue struct {
	*heldFake
	failed bool
}

func (q *retryQueue) CancelNativeQueued(ctx context.Context, r platforms.CancelNativeQueuedRequest) error {
	if !q.failed && r.ID == "b" {
		q.failed = true
		return errors.New("cancel failed")
	}
	return q.heldFake.CancelNativeQueued(ctx, r)
}

func TestSwitchRetryNativeFIFO(t *testing.T) {
	for _, remove := range []bool{false, true} {
		f := newSwitchFixture(t, platforms.Capabilities{})
		f.source.status, f.source.childBusy, f.source.tasks, f.source.native, f.source.permissions = db.StatusDone, false, nil, nil, nil
		q := &retryQueue{heldFake: &heldFake{workFake: f.source, held: []platforms.NativeQueuedMessage{{ID: "a", Text: "first"}, {ID: "b", Text: "second"}}}}
		lookup := f.m.Lookup
		f.m.Lookup = func(id platforms.ID) (platforms.Platform, bool) {
			if id == "codex" {
				return q, true
			}
			return lookup(id)
		}
		for i, want := range []int{http.StatusConflict, http.StatusOK} {
			var c platforms.SwitchConfirmation
			if err := json.Unmarshal(switchOn(f.m, t.Context(), "codex", switchRoot, "future", "").Body.Bytes(), &c); err != nil {
				t.Fatal(err)
			}
			w := switchOn(f.m, t.Context(), "codex", switchRoot, "future", c.Token)
			if w.Code != want {
				t.Errorf("try %d: %s", i, w.Body.String())
				break
			}
			if remove && i == 0 {
				rows, _ := f.store.ListQueuedMessages(t.Context(), "codex", switchRoot)
				if _, err := f.store.DeleteQueuedMessage(t.Context(), rows[1].ID); err != nil {
					t.Fatal(err)
				}
			}
		}
		if got := f.queued(t, "future", switchDest); !slices.Equal(got, []string{"first", "second", "then deploy"}) {
			t.Errorf("queue %v", got)
		}
	}
}

type defaultPolicy struct{ *workFake }

func (defaultPolicy) PermissionRules(context.Context, string) ([]platforms.PermissionRule, error) {
	return nil, nil
}

func TestSwitchDefaultPolicy(t *testing.T) {
	f := newSwitchFixture(t, platforms.Capabilities{PermissionRules: true})
	f.source.status, f.source.childBusy, f.source.tasks, f.source.native, f.source.permissions = db.StatusDone, false, nil, nil, nil
	lookup := f.m.Lookup
	f.m.Lookup = func(id platforms.ID) (platforms.Platform, bool) {
		if id == "codex" {
			return defaultPolicy{f.source}, true
		}
		return lookup(id)
	}
	var c platforms.SwitchConfirmation
	if err := json.Unmarshal(switchOn(f.m, t.Context(), "codex", switchRoot, "future", "").Body.Bytes(), &c); err != nil {
		t.Fatal(err)
	}
	w := switchOn(f.m, t.Context(), "codex", switchRoot, "future", c.Token)
	if w.Code != 200 || !slices.Contains(f.calls.calls, "rules future "+switchDest+" 0") {
		t.Fatal(w.Body.String(), f.calls.calls)
	}
}

func TestUnstoppableJobPreflight(t *testing.T) {
	f := newSwitchFixture(t, platforms.Capabilities{Abort: true, BackgroundTaskStop: true})
	f.source.native = append(f.source.native, platforms.NativeWork{ID: "job:image", Kind: "job"})
	w := switchOn(f.m, t.Context(), "codex", switchRoot, "future", "")
	if w.Code != http.StatusConflict || json.Valid(w.Body.Bytes()) {
		t.Fatal(w.Body.String())
	}
}

func TestClosedHistoryFailureBeforeStops(t *testing.T) {
	f := newSwitchFixture(t, platforms.Capabilities{Abort: true, BackgroundTaskStop: true})
	if err := f.m.commit(t.Context(), Segment{Root: switchChild, Binding: switchChild, Platform: "broken"}, Segment{Binding: switchRoot, Platform: "codex"}, 2); err != nil {
		t.Fatal(err)
	}
	a, err := f.m.Active(t.Context(), switchRoot)
	if err != nil {
		t.Fatal(err)
	}
	ctx := WithSegment(t.Context(), a)
	lookup := f.m.Lookup
	f.m.Lookup = func(id platforms.ID) (platforms.Platform, bool) {
		if id == "broken" {
			return brokenFake{}, true
		}
		return lookup(id)
	}
	var c platforms.SwitchConfirmation
	if err := json.Unmarshal(switchOn(f.m, ctx, "codex", switchRoot, "future", "").Body.Bytes(), &c); err != nil {
		t.Fatal(err)
	}
	w := switchOn(f.m, ctx, "codex", switchRoot, "future", c.Token)
	if w.Code < 400 || len(f.calls.calls) > 0 {
		t.Fatal(w.Code, f.calls.calls)
	}
}
