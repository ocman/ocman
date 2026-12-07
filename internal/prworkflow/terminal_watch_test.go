package prworkflow

import (
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/forge"
)

func TestWatchRetainsUpdatesWhileSessionUnavailable(t *testing.T) {
	x := newFixture(t)
	x.link(t)
	x.watch(t)
	x.ready = false
	x.f.checks = forge.CIStatus{State: forge.CIStateFailure, Checks: []forge.Check{{Name: "tests", State: forge.CIStateFailure}}}
	x.m.sweep(t.Context())
	if !strings.Contains(x.only(t).Pending, "Failed checks: tests") {
		t.Fatal("failed check update not retained")
	}
	x.f.remarks = []forge.Remark{{ID: "review", Author: "other", Body: "Please fix"}}
	x.m.sweep(t.Context())
	if l := x.only(t); !l.Watching || !strings.Contains(l.Pending, "Failed checks: tests") || !strings.Contains(l.Pending, "new or edited") {
		t.Fatal("polling overwrote pending update", l)
	}
	x.ready = true
	x.m.sweep(t.Context())
	if len(x.sent) != 1 || x.only(t).Pending != "" {
		t.Fatal("pending updates not delivered together once ready")
	}
}
