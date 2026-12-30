package prworkflow

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/forge/forgehttp"
)

// batchForge summarizes many commits at once, like GitHub.
type batchForge struct {
	*overviewForge
	batches   [][]forge.Commit
	summaries map[forge.Commit]forge.CheckSummary
	batchErr  error
}

func (f *batchForge) CheckSummaries(_ context.Context, commits []forge.Commit) (map[forge.Commit]forge.CheckSummary, forge.RateLimit, error) {
	f.batches = append(f.batches, commits)
	return f.summaries, forge.RateLimit{}, f.batchErr
}

func newBatchFixture(t *testing.T) (*overviewFixture, *batchForge) {
	x := newOverviewFixture(t)
	f := &batchForge{overviewForge: x.of}
	x.m.d.ResolveForge = func(forge.Remote) (forge.Forge, bool) { return f, true }
	for n, sha := range map[int]string{1: "one", 2: "two", 3: "three"} {
		pr := x.pr(n, "open", time.Duration(n)*time.Hour)
		pr.HeadSHA = sha
		x.of.prs[n] = pr
		x.store(t, "s"+sha, n, func(l *Link) { l.PR = pr })
	}
	return x, f
}

func TestOverviewSummarizesChecksInOneRequest(t *testing.T) {
	x, f := newBatchFixture(t)
	x.of.prs[3] = x.pr(3, "merged", 0)
	failing := forge.CheckSummary{State: forge.CIStateFailure, Failing: 2, Total: 5, Done: 4}
	f.summaries = map[forge.Commit]forge.CheckSummary{{Repo: "team/repo", SHA: "one"}: failing}
	x.settle(t, "")
	if len(f.batches) != 1 || len(f.batches[0]) != 2 || len(x.of.checked) != 0 {
		t.Fatalf("want one request for the two open PRs: batches=%v single=%v", f.batches, x.of.checked)
	}
	got := x.read(t, "")
	if got.Refreshing || len(got.PullRequests) != 2 {
		t.Fatalf("%+v", got)
	}
	if first := got.PullRequests[0]; first.Checks == nil || *first.Checks != failing || first.NextStep != stepNeeds {
		t.Fatalf("first: %+v", first)
	}
	if missing := got.PullRequests[1].Checks; missing != nil {
		t.Fatalf("an unread commit must not look checked: %+v", missing)
	}
}

func TestOverviewBatchFailures(t *testing.T) {
	limited := &forgehttp.ResponseError{Status: http.StatusTooManyRequests, RateLimit: forge.RateLimit{Limited: true}}
	for name, tc := range map[string]struct {
		err    error
		paused bool
	}{"rate limited": {limited, true}, "timeout": {errors.New("timeout"), false}} {
		t.Run(name, func(t *testing.T) {
			x, f := newBatchFixture(t)
			f.batchErr = tc.err
			x.settle(t, "")
			if again := x.read(t, ""); again.Refreshing || len(again.PullRequests) != 3 || len(f.batches) != 1 {
				t.Fatalf("retried at once: %+v after %d requests", again, len(f.batches))
			}
			if got := x.m.pausedUntil("github/github.com").After(x.now); got != tc.paused {
				t.Fatalf("paused=%v want %v", got, tc.paused)
			}
		})
	}
}

// A status error on one PR says nothing about the heads read before it.
func TestOverviewReadsQueuedChecksAfterAStatusError(t *testing.T) {
	x, f := newBatchFixture(t)
	x.of.onLookup = func() {
		if len(x.of.looked) == 2 {
			x.of.err = errors.New("timeout")
		}
	}
	f.summaries = map[forge.Commit]forge.CheckSummary{{Repo: "team/repo", SHA: "one"}: {State: forge.CIStateSuccess, Total: 1, Done: 1}}
	x.settle(t, "")
	if len(x.of.looked) != 2 || len(f.batches) != 1 || len(f.batches[0]) != 1 || f.batches[0][0].SHA != "one" {
		t.Fatalf("lookups=%v batches=%v", x.of.looked, f.batches)
	}
	got := x.read(t, "")
	if got.Refreshing || got.PullRequests[0].Checks == nil || got.PullRequests[1].Checks != nil {
		t.Fatalf("%+v", got)
	}
}
