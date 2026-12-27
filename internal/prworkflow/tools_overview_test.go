package prworkflow

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/platforms"
)

func TestNextStep(t *testing.T) {
	now := time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)
	yes, no := true, false
	checks := func(state forge.CIState) *overviewChecks { return &overviewChecks{State: state} }
	passed, failed := checks(forge.CIStateSuccess), checks(forge.CIStateFailure)
	for _, tc := range []struct {
		name      string
		status    string
		mergeable *bool
		checks    *overviewChecks
		age       time.Duration
		want      nextStep
	}{
		{"ready", "open", &yes, passed, time.Hour, stepReady},
		{"failing", "open", &yes, failed, time.Hour, stepNeeds},
		{"failing with unknown merge state", "open", nil, failed, time.Hour, stepNeeds},
		{"conflict wins over checks", "open", &no, passed, time.Hour, stepNeeds},
		{"conflict before checks are read", "open", &no, nil, time.Hour, stepNeeds},
		{"failing draft", "draft", &yes, failed, time.Hour, stepNeeds},
		{"draft", "draft", &yes, passed, time.Hour, stepWaiting},
		{"running", "open", &yes, checks(forge.CIStatePending), time.Hour, stepWaiting},
		{"unknown checks", "open", &yes, checks(forge.CIStateUnknown), time.Hour, stepWaiting},
		{"unread checks", "open", &yes, nil, time.Hour, stepWaiting},
		{"unknown merge state", "open", nil, passed, time.Hour, stepWaiting},
		{"exactly two weeks", "open", &yes, passed, overviewStaleAfter, stepReady},
		{"stale whatever its status", "open", &no, failed, overviewStaleAfter + time.Second, stepStale},
	} {
		if got := nextStepOf(forge.PR{Status: tc.status, Mergeable: tc.mergeable, UpdatedAt: now.Add(-tc.age)}, tc.checks, now); got != tc.want {
			t.Errorf("%s: %s, want %s", tc.name, got, tc.want)
		}
	}
	if got := nextStepOf(forge.PR{Status: "open"}, passed, now); got != stepStale {
		t.Errorf("unknown activity: %s", got)
	}
}

// The page keeps its own labels, so they are compared with the tool's.
func TestOverviewStepsMatchThePage(t *testing.T) {
	source, err := os.ReadFile("../../frontend/src/lib/pullRequestsApi.ts")
	if err != nil {
		t.Fatal(err)
	}
	var page, tool []string
	for _, found := range regexp.MustCompile(`\{ id: '(\w+)', label: '([^']+)'`).FindAllStringSubmatch(string(source), -1) {
		page = append(page, found[1]+": "+found[2])
	}
	for _, step := range overviewSteps {
		tool = append(tool, string(step.step)+": "+step.label)
	}
	if !slices.Equal(page, tool) {
		t.Fatalf("page groups %v, tool groups %v", page, tool)
	}
}

func (x *overviewFixture) call(t *testing.T, args map[string]any) (toolOverview, string, bool) {
	t.Helper()
	args["action"] = "overview"
	result, err := x.m.Tools()[0].Handler(t.Context(), toolRequest(args))
	if err != nil {
		t.Fatal(err)
	}
	text := toolText(t, result)
	var out toolOverview
	if !result.IsError {
		if err := json.Unmarshal([]byte(text), &out); err != nil {
			t.Fatalf("%s: %v", text, err)
		}
	}
	return out, text, result.IsError
}

func (o toolOverview) numbers() map[nextStep][]int {
	out := map[nextStep][]int{}
	for _, group := range o.Groups {
		for _, pr := range group.PullRequests {
			out[group.Step] = append(out[group.Step], pr.Number)
		}
	}
	return out
}

func TestPRToolOverviewMatchesThePage(t *testing.T) {
	x := newOverviewFixture(t)
	yes, no := true, false
	for n, mergeable := range map[int]*bool{1: &yes, 2: &no, 3: nil} {
		x.of.prs[n] = x.pr(n, "open", time.Duration(n)*time.Hour)
		pr := x.of.prs[n]
		pr.Mergeable = mergeable
		x.of.prs[n] = pr
		x.store(t, "s", n, func(l *Link) { l.PR = pr })
	}
	x.add(t, "old", 4, 30*24*time.Hour)

	first, _, _ := x.call(t, map[string]any{})
	if !first.Refreshing || first.Total != 4 || len(first.numbers()[stepReady]) != 0 {
		t.Fatalf("unread checks cannot be ready: %+v", first)
	}
	<-x.done
	got, text, _ := x.call(t, map[string]any{})
	want := map[nextStep]int{stepNeeds: 2, stepReady: 1, stepWaiting: 3, stepStale: 4}
	for i, group := range got.Groups {
		if group.Step != overviewSteps[i].step || group.Label != overviewSteps[i].label || group.Count != 1 || group.PullRequests[0].Number != want[group.Step] {
			t.Fatalf("group %d: %+v", i, group)
		}
	}
	pr := got.Groups[1].PullRequests[0]
	if pr.State != "open" || pr.Remote.Repo != "team/repo" || pr.Checks == nil || pr.Checks.Total != 1 || len(pr.Sessions) != 1 || pr.Sessions[0].RemoteID != "local" || pr.Sessions[0].Title != "Title of s" {
		t.Fatalf("PR: %+v", pr)
	}
	if strings.Contains(text, "headSha") || strings.Contains(text, `"body"`) {
		t.Fatalf("not compact: %s", text)
	}
	for _, row := range x.read(t, "").PullRequests {
		if want[row.NextStep] != row.Number {
			t.Fatalf("page groups #%d as %s", row.Number, row.NextStep)
		}
	}
}

func TestPRToolOverviewMachinesAndFilters(t *testing.T) {
	x := newOverviewFixture(t)
	x.add(t, "s1", 1, time.Hour)
	x.remoteSnapshot(platforms.PullRequestSidebarLink{SessionID: "r2", Number: 2, PR: x.pr(2, "open", time.Hour)})
	x.m.d.Machines = func(context.Context) ([]Machine, error) {
		return []Machine{
			{ID: "box", Name: "host:9", AgentName: "Refused clone"},
			{ID: "box", Name: "10.0.0.1:8230", AgentName: "Box", Platforms: []string{"r-box:opencode"}},
			{ID: "off", Name: "10.0.0.2:8230", AgentName: "Remote 2"},
		}, nil
	}
	all, text, _ := x.call(t, map[string]any{})
	if all.Total != 2 || !slices.Equal(all.UnavailableMachines, []toolOverviewMachine{{Name: "Refused clone"}, {Name: "Remote 2", RemoteID: "off"}}) {
		t.Fatalf("%+v", all)
	}
	if !strings.Contains(text, `"machine": "Box"`) || strings.Contains(text, "10.0.0") {
		t.Fatalf("machines must be named without their address: %s", text)
	}
	for _, tc := range []struct {
		args        map[string]any
		want        []int
		unavailable int
	}{
		{map[string]any{"remote_id": "box"}, []int{2}, 0},
		{map[string]any{"remote_id": "local"}, []int{1}, 0},
		{map[string]any{"host": "github.com", "repo": "Team/Repo"}, []int{1, 2}, 2},
		{map[string]any{"repo": "team/other"}, nil, 2},
		{map[string]any{"host": "git.example.com"}, nil, 2},
	} {
		got, text, failed := x.call(t, tc.args)
		numbers := got.numbers()[stepWaiting]
		numbers = append(numbers, got.numbers()[stepStale]...)
		slices.Sort(numbers)
		if ready := got.numbers()[stepReady]; failed || len(ready) > 0 || !slices.Equal(numbers, tc.want) || len(got.UnavailableMachines) != tc.unavailable {
			t.Errorf("%v: %s", tc.args, text)
		}
	}
	for name, args := range map[string]map[string]any{
		"disconnected machine": {"remote_id": "off"},
		"unknown machine":      {"remote_id": "elsewhere"},
		"mistyped machine":     {"remote_id": 1},
		"mistyped refresh":     {"refresh": "yes"},
		"zero limit":           {"limit": 0.0},
		"fractional limit":     {"limit": 1.5},
		"huge limit":           {"limit": 501.0},
		"mistyped limit":       {"limit": "all"},
	} {
		if _, text, failed := x.call(t, args); !failed {
			t.Errorf("%s accepted: %s", name, text)
		}
	}
	x.m.d.Machines = func(context.Context) ([]Machine, error) { return nil, errors.New("secret path") }
	if _, text, failed := x.call(t, map[string]any{}); !failed || strings.Contains(text, "secret") {
		t.Errorf("unknown machines must not look like a complete list: %s", text)
	}
	x.m.d.DB = nil
	if _, _, failed := x.call(t, map[string]any{}); !failed {
		t.Error("answered without storage")
	}
}

// A limit keeps the most urgent groups, and the counts stay complete.
func TestPRToolOverviewLimit(t *testing.T) {
	x := newOverviewFixture(t)
	x.add(t, "s1", 1, time.Hour)
	x.add(t, "s2", 2, 2*time.Hour)
	x.add(t, "s3", 3, 30*24*time.Hour)
	got, text, failed := x.call(t, map[string]any{"limit": 1.0})
	waiting, stale := got.Groups[2], got.Groups[3]
	if failed || got.Total != 3 || got.Returned != 1 || waiting.Count != 2 || len(waiting.PullRequests) != 1 || waiting.PullRequests[0].Number != 1 || stale.Count != 1 || len(stale.PullRequests) != 0 {
		t.Fatal(text)
	}
	if got, text, _ := x.call(t, map[string]any{}); got.Returned != 3 {
		t.Fatal(text)
	}
}

// A connected machine that has not synced its links is reported, not refused.
func TestPRToolOverviewReportsASyncingMachine(t *testing.T) {
	x := newOverviewFixture(t)
	x.remoteSnapshot()
	x.m.d.SidebarLinks = func(string) ([]platforms.PullRequestSidebarLink, platforms.PullRequestSidebarStatus) {
		return nil, platforms.PRSidebarUnsupported
	}
	got, text, failed := x.call(t, map[string]any{"remote_id": "box"})
	if failed || got.Total != 0 || !slices.Equal(got.UnavailableMachines, []toolOverviewMachine{{Name: "Box", RemoteID: "box"}}) {
		t.Fatal(text)
	}
}

func TestPRToolOverviewForcesARefresh(t *testing.T) {
	x := newOverviewFixture(t)
	x.add(t, "s1", 1, time.Hour)
	x.settle(t, "")
	x.reset()
	x.now = x.now.Add(time.Minute)
	if got, _, _ := x.call(t, map[string]any{}); got.Refreshing {
		t.Fatal("fresh rows were reread")
	}
	if got, _, _ := x.call(t, map[string]any{"refresh": true}); !got.Refreshing {
		t.Fatal("refresh ignored")
	}
	<-x.done
}
