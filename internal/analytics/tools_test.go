package analytics

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mark3labs/mcp-go/mcp"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/statev2"
	"github.com/ocman/ocman/internal/testutil"
)

// tokenPrices knows one model and has no cache-write price for it.
type tokenPrices struct{}

func (tokenPrices) CalcCost(model string, in, out, read, _ int64) float64 {
	if model != "p/priced" {
		return 0
	}
	return float64(in)*0.01 + float64(out)*0.02 + float64(read)*0.001
}

func callUsage(t *testing.T, m *Module, args map[string]any, out any) string {
	t.Helper()
	tools := m.Tools()
	if len(tools) != 1 || tools[0].Tool.Name != "usage" {
		t.Fatalf("tools = %+v", tools)
	}
	result, err := tools[0].Handler(t.Context(), mcp.CallToolRequest{Params: mcp.CallToolParams{Name: "usage", Arguments: args}})
	if err != nil {
		t.Fatal(err)
	}
	text := testutil.ResultText(result)
	if result.IsError != (out == nil) {
		t.Fatalf("%v = %s", args, text)
	}
	if out != nil {
		reflect.ValueOf(out).Elem().SetZero() // decoding would keep earlier rows' fields
		if err := json.Unmarshal([]byte(text), out); err != nil {
			t.Fatalf("%s: %v", text, err)
		}
	}
	return text
}

// usageToolFixture stores requests around midnight today in a project, its
// managed worktree and its neighbors, and on both sides of the default window.
func usageToolFixture(t *testing.T) (*fixture, time.Time) {
	t.Helper()
	f := newFixture(t)
	t.Cleanup(f.Finalize)
	f.prices = tokenPrices{}
	now := time.Now()
	f.now = func() time.Time { return now } // a run may cross midnight
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	for id, dir := range map[string]string{"root": "/src/repo", "tree": "/src/.worktrees/repo/fix/internal", "sibling": "/src/repo2", "free": "/else", "edge": "/edge"} {
		if _, err := f.raw.Exec(`INSERT INTO session(id,title,directory,time_created,time_updated) VALUES(?,?,?,1,1)`, id, id, dir); err != nil {
			t.Fatal(err)
		}
	}
	for i, r := range []struct {
		session, model, usage string
		at                    time.Time
	}{
		{"root", "priced", `"cost":0.5,"tokens":{"input":10,"output":5}`, today.AddDate(0, 0, -1)},
		{"root", "priced", `"tokens":{"input":100,"output":10,"cache":{"read":1000,"write":7}}`, today},
		{"root", "mystery", `"tokens":{"input":40,"output":2}`, today},
		{"root", "priced", `"usageAvailable":false`, today},
		{"tree", "priced", `"cost":2`, today},
		{"sibling", "priced", `"cost":64,"tokens":{"input":1}`, today},
		{"free", "silent", `"finish":"stop"`, today},
		{"edge", "priced", `"cost":1,"tokens":{"input":1}`, today.AddDate(0, 0, -6)},
		{"root", "priced", `"cost":128,"tokens":{"input":1}`, today.AddDate(0, 0, -6).Add(-time.Millisecond)},
	} {
		data := fmt.Sprintf(`{"role":"assistant","providerID":"p","modelID":%q,%s}`, r.model, r.usage)
		if _, err := f.raw.Exec(`INSERT INTO message(id,session_id,time_created,data) VALUES(?,?,?,?)`, fmt.Sprint("m", i), r.session, r.at.UnixMilli(), data); err != nil {
			t.Fatal(err)
		}
	}
	f.importFixture()
	return f, today
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestUsageSummaryForProject(t *testing.T) {
	f, today := usageToolFixture(t)
	var got usageSummaryResult
	callUsage(t, f.Module, map[string]any{"action": "summary", "directory": "/src/repo/", "intent": "Check spend"}, &got)
	total := got.Total
	if total.Sessions != 2 || total.Requests != 5 || *total.Tokens != (usageTokens{150, 17, 1000, 7}) {
		t.Fatalf("total = %+v %+v", total, total.Tokens)
	}
	// 100*.01 + 10*.02 + 1000*.001 estimated, beside .5 + 2 reported.
	if c := total.CostUSD; !near(c.Reported, 2.5) || !near(c.Estimated, 2.2) || !near(c.Total, 4.7) {
		t.Fatalf("cost = %+v", c)
	}
	// The worktree request has a cost without tokens; one request has neither.
	if *total.Unknown != (usageUnknown{RequestsWithoutTokens: 2, RequestsWithoutCost: 1, UnpricedTokens: 49}) {
		t.Fatalf("unknown = %+v", total.Unknown)
	}
	if got.Machine != "local" || got.Directory != "/src/repo" || !got.HistoryComplete || got.RowsTotal != 2 || got.GroupBy != "model" ||
		got.From != today.AddDate(0, 0, -6).Format(time.RFC3339) || got.To != today.AddDate(0, 0, 1).Format(time.RFC3339) {
		t.Fatalf("coverage = %+v", got)
	}
	if got.Rows[0].Name != "p/priced" || got.Rows[1].Name != "p/mystery" || got.Rows[1].CostUSD != nil || got.Rows[1].Unknown.UnpricedTokens != 42 {
		t.Fatalf("rows = %+v", got.Rows)
	}

	callUsage(t, f.Module, map[string]any{"action": "summary", "directory": "/src/repo", "group_by": "day"}, &got)
	if len(got.Rows) != 2 || got.Rows[0].Name != today.Format(time.DateOnly) || got.Rows[1].Requests != 1 || got.Rows[1].Unknown != nil {
		t.Fatalf("days = %+v", got.Rows)
	}
	// A worktree path selects that worktree alone.
	callUsage(t, f.Module, map[string]any{"action": "summary", "directory": "/src/.worktrees/repo/fix"}, &got)
	if got.Total.Sessions != 1 || got.Total.Tokens != nil || got.Total.CostUSD.Total != 2 {
		t.Fatalf("worktree = %+v", got.Total)
	}
}

func TestUsageSummaryAcrossProjects(t *testing.T) {
	f, today := usageToolFixture(t)
	var got usageSummaryResult
	callUsage(t, f.Module, map[string]any{"action": "summary", "group_by": "project", "limit": float64(2)}, &got)
	if got.RowsTotal != 4 || len(got.Rows) != 2 || got.Rows[0].Name != "/src/repo2" || got.Rows[1].Name != "/src/repo" || got.Total.Sessions != 5 {
		t.Fatalf("projects = %+v", got)
	}
	day := today.AddDate(0, 0, -1).Format(time.DateOnly)
	callUsage(t, f.Module, map[string]any{"action": "summary", "from": day, "to": day}, &got)
	if got.Total.Requests != 1 || got.Total.CostUSD.Total != 0.5 {
		t.Fatalf("one day = %+v", got.Total)
	}
	// Usage nobody recorded is unknown, not free.
	text := callUsage(t, f.Module, map[string]any{"action": "summary", "directory": "/else"}, &got)
	if got.Total.Requests != 1 || got.Total.Unknown.RequestsWithoutCost != 1 || !strings.Contains(text, `"tokens": null`) || !strings.Contains(text, `"cost_usd": null`) {
		t.Fatalf("silent = %s", text)
	}
	text = callUsage(t, f.Module, map[string]any{"action": "summary", "directory": "/nowhere"}, &got)
	if !strings.Contains(text, `"rows": []`) || !strings.Contains(text, `"cost_usd": null`) {
		t.Fatalf("nothing recorded = %s", text)
	}
}

func TestUsageSummaryCountsSideQuestionsAsCostOnly(t *testing.T) {
	f, today := usageToolFixture(t)
	f.seedHistory.Helpers = statev2.HelperInstanceID("owner")
	if err := f.seedHistory.Store.RecordHelperUsage(t.Context(), "owner", statev2.HelperUsage{ID: "ocm_11111111-1111-4111-8111-111111111111", SessionID: "root",
		Directory: "/src/repo", StartedAt: today.UnixMilli(), CompletedAt: today.UnixMilli() + 1, Models: []statev2.HelperModelUsage{{Provider: "p", Model: "side", Cost: 3, Input: 4}}}); err != nil {
		t.Fatal(err)
	}
	var got usageSummaryResult
	callUsage(t, f.Module, map[string]any{"action": "summary", "directory": "/src/repo"}, &got)
	if got.Total.Sessions != 2 || got.Total.Requests != 5 || !near(got.Total.CostUSD.Reported, 5.5) || got.Rows[0].Name != "p/priced" || got.Rows[1].Name != "p/side" || got.Rows[1].Sessions != 0 {
		t.Fatalf("side question = %+v", got)
	}
}

func TestUsageSummaryReportsHistoryState(t *testing.T) {
	f, _ := usageToolFixture(t)
	checked := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	f.seedHistory.CheckedAt = func() time.Time { return checked }
	f.seedHistory.Instances = func() ([]string, bool) { return []string{"fixture"}, false }
	var got usageSummaryResult
	callUsage(t, f.Module, map[string]any{"action": "summary"}, &got)
	if got.HistoryComplete || got.HistoryChecked != "2026-01-02T03:04:05Z" || got.Total.Requests != 8 {
		t.Fatalf("partial history = %+v", got)
	}
	f.seedHistory.Instances = func() ([]string, bool) { return nil, false }
	if text := callUsage(t, f.Module, map[string]any{"action": "summary"}, nil); !strings.Contains(text, "unknown") {
		t.Fatalf("no history = %s", text)
	}
	callUsage(t, NewModule(Deps{}), map[string]any{"action": "summary"}, nil)
}

func TestUsageToolRejectsBadInput(t *testing.T) {
	m := NewModule(Deps{})
	for want, args := range map[string]map[string]any{
		"action is required":       {},
		"unknown action":           {"action": "spend"},
		"this machine only":        {"action": "summary", "remote_id": "box"},
		"model is not an input":    {"action": "summary", "model": "x"},
		"days is not an input":     {"action": "quota", "days": 3.0},
		"days must be":             {"action": "summary", "days": 367.0},
		"limit must be":            {"action": "summary", "limit": 1.5},
		"directory must be a non":  {"action": "summary", "directory": 3.0},
		"directory must be an abs": {"action": "summary", "directory": "repo"},
		"group_by must be":         {"action": "summary", "group_by": "hour"},
		"use either days":          {"action": "summary", "days": 1.0, "from": "2026-01-01", "to": "2026-01-02"},
		"both be dates":            {"action": "summary", "from": "2026-01-01"},
		"with from first":          {"action": "summary", "from": "2026-01-02", "to": "2026-01-01"},
		"from must be after 1970":  {"action": "summary", "from": "1970-01-01", "to": "1970-01-02"},
		"must span 1 to 366":       {"action": "summary", "from": "2024-01-01", "to": "2026-01-01"},
	} {
		if text := callUsage(t, m, args, nil); !strings.Contains(text, want) {
			t.Errorf("%v = %q, want %q", args, text, want)
		}
	}
	var help map[string]any
	callUsage(t, m, map[string]any{"action": "help", "remote_id": "local"}, &help)
	for _, action := range help["actions"].([]any) {
		if help[action.(string)] == nil {
			t.Errorf("help lacks %v", action)
		}
	}
}

type quotaResult struct {
	Machine  string         `json:"machine"`
	Accounts []quotaAccount `json:"accounts"`
}

func TestUsageQuotaSharesDashboardCache(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		p := &subscriptionPlatform{id: "claudecode", account: &providerprotocol.Account{SubscriptionType: "max",
			RateLimits: []providerprotocol.RateLimit{{Name: "five_hour", Utilization: .4, ResetsAt: now.Add(20 * time.Second).UnixMilli()}, {Name: "weekly", Utilization: 1}},
			Budgets:    []platforms.ProviderBudget{{ID: "private-budget-id", Name: "Monthly", LimitUSD: 10, SpentUSD: 4, RemainingUSD: 6}},
		}}
		idle := &subscriptionPlatform{id: "codex", account: &providerprotocol.Account{}}
		out := &subscriptionPlatform{id: "opencode", err: platforms.ErrNotFound}
		down := &subscriptionPlatform{id: "antigravity", err: errors.New("secret-token")}
		m := newTestModule(Deps{Platforms: func() []platforms.Platform { return []platforms.Platform{p, idle, out, down} }})
		defer m.Finalize()
		moduleRead := func() (got quotaResult, text string) {
			text = callUsage(t, m, map[string]any{"action": "quota"}, &got)
			return got, text
		}
		if _, err := m.readSubscriptionUsage(t.Context(), nil); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Second)
		got, text := moduleRead()
		a := got.Accounts[0]
		if p.calls != 1 || got.Machine != "local" || len(got.Accounts) != 4 || *a.AgeSeconds != 10 || !a.QuotaKnown || a.Plan != "max" ||
			a.Windows[0].Name != "5 hours" || *a.Windows[0].UsedPercent != 40 || *a.Windows[0].RemainingPercent != 60 || a.Windows[0].ResetsAt == "" ||
			*a.Windows[1].RemainingPercent != 0 || *a.Budgets[0].RemainingUSD != 6 {
			t.Fatalf("calls %d, quota = %s", p.calls, text)
		}
		for i, status := range []string{"ok", "ok", "signed_out", "upstream_error"} {
			if account := got.Accounts[i]; account.Status != status || account.QuotaKnown != (i == 0) {
				t.Errorf("account = %+v, want %s", account, status)
			}
		}
		if strings.Contains(text, "secret-token") || strings.Contains(text, "private-budget-id") {
			t.Fatalf("private detail returned: %s", text)
		}
		// The cached reading predates this window's reset.
		time.Sleep(20 * time.Second)
		got, text = moduleRead()
		if w := got.Accounts[0].Windows[0]; p.calls != 1 || w.UsedPercent != nil || w.RemainingPercent != nil || w.ResetsAt == "" {
			t.Fatalf("calls %d, reset window = %s", p.calls, text)
		}
	})
}

func TestUsageQuotaHidesEmailLabels(t *testing.T) {
	p := &subscriptionPlatform{id: "claudecode", account: &providerprotocol.Account{SubscriptionType: "owner@example.com",
		RateLimits: []providerprotocol.RateLimit{{Name: "owner@example.com"}},
		Budgets:    []platforms.ProviderBudget{{Name: "owner@example.com", Description: "for owner@example.com", ResetsAt: "2020-01-01T00:00:00Z", SpentUSD: 1}}}}
	m := newTestModule(Deps{SubscriptionSources: func(context.Context) ([]SubscriptionSource, error) {
		return []SubscriptionSource{{Key: "cnx_1", Name: "owner@example.com", Platform: p}, {Key: "cnx_2", Name: "Work (owner@example.com)", Platform: p},
			{Key: "cnx_3", Name: "Work", Platform: p}, {Key: "owner@example.com", Name: "owner@example.com", Platform: p}}, nil
	}})
	t.Cleanup(m.Finalize)
	var got quotaResult
	text := callUsage(t, m, map[string]any{"action": "quota"}, &got)
	if strings.Contains(text, "@") {
		t.Fatalf("email returned: %s", text)
	}
	for i, want := range [][2]string{{"cnx_1", "cnx_1"}, {"cnx_2", "cnx_2"}, {"cnx_3", "Work"}, {"account-4", "account-4"}} {
		if a := got.Accounts[i]; a.ID != want[0] || a.Name != want[1] || a.Budgets[0].SpentUSD != nil {
			t.Errorf("account = %+v, want %v", a, want)
		}
	}
}

func TestUsageQuotaFailures(t *testing.T) {
	m := newTestModule(Deps{SubscriptionSources: func(context.Context) ([]SubscriptionSource, error) {
		return nil, errors.New("private connection store detail")
	}})
	if text := callUsage(t, m, map[string]any{"action": "quota"}, nil); strings.Contains(text, "private") {
		t.Fatalf("detail returned: %s", text)
	}
}

func TestUsageSummaryStartsAtLocalMidnight(t *testing.T) {
	f, today := usageToolFixture(t)
	var got usageSummaryResult
	callUsage(t, f.Module, map[string]any{"action": "summary", "group_by": "day"}, &got)
	if first := got.Rows[len(got.Rows)-1]; first.Name != today.AddDate(0, 0, -6).Format(time.DateOnly) || first.Requests != 1 || first.CostUSD.Total != 1 {
		t.Fatalf("first day = %+v", got.Rows)
	}
}

// Some zones skip midnight when daylight saving starts.
func TestUsageDaysAroundSkippedMidnight(t *testing.T) {
	local := time.Local
	t.Cleanup(func() { time.Local = local })
	for _, tc := range []struct{ zone, date, since, until string }{
		{"America/Santiago", "2025-09-07", "2025-09-07T01:00:00-03:00", "2025-09-08T00:00:00-03:00"},
		{"Africa/Cairo", "2025-04-25", "2025-04-25T01:00:00+03:00", "2025-04-26T00:00:00+03:00"},
	} {
		zone, err := time.LoadLocation(tc.zone)
		if err != nil {
			t.Skip(err)
		}
		time.Local = zone
		noon, err := time.ParseInLocation(time.DateOnly+" 15", tc.date+" 12", zone)
		if err != nil {
			t.Fatal(err)
		}
		for _, args := range []map[string]any{{"days": 1.0}, {"from": tc.date, "to": tc.date}} {
			q, err := parseUsageQuery(args, noon)
			if since, until := q.since.Format(time.RFC3339), q.until.Format(time.RFC3339); err != nil || since != tc.since || until != tc.until {
				t.Errorf("%s %v = %s to %s, %v", tc.zone, args, since, until, err)
			}
		}
	}
}

func TestUsageToolStaysQuietWhenCancelled(t *testing.T) {
	f, _ := usageToolFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, result := range []*mcp.CallToolResult{f.toolSummary(ctx, nil), f.toolQuota(ctx)} {
		if text := testutil.ResultText(result); !result.IsError || text != "request cancelled" {
			t.Errorf("cancelled = %s", text)
		}
	}
}
