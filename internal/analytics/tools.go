package analytics

import (
	"context"
	"fmt"
	"maps"
	"math"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	mcplib "github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/db"
	internalmcp "github.com/ocman/ocman/internal/mcp"
	"github.com/ocman/ocman/internal/pricing"
	"github.com/ocman/ocman/internal/state"
)

const (
	usageDefaultDays  = 7
	usageMaxDays      = 366
	usageDefaultLimit = 10
	usageMaxLimit     = 100
	usageMachine      = "local"
)

// Tools contributes the read-only usage and quota lookup.
func (m *Module) Tools() []server.ServerTool {
	return []server.ServerTool{{Tool: mcplib.NewTool("usage",
		mcplib.WithDescription("Look up spend and remaining quota on this machine. Action summary returns cost, tokens and session counts for a period, optionally for one project, split by model, day or project; action quota returns each subscription account's used and remaining quota and reset times. Read-only. Null means unknown, never zero. Use action help for inputs and examples."),
		mcplib.WithReadOnlyHintAnnotation(true),
		mcplib.WithDestructiveHintAnnotation(false),
		mcplib.WithOpenWorldHintAnnotation(false),
		mcplib.WithString("action", mcplib.Required(), mcplib.Enum("help", "summary", "quota")),
		mcplib.WithString("directory", mcplib.Description("summary: only this project, as an absolute path on this machine. Includes its subdirectories and managed worktrees. Omit for all projects.")),
		mcplib.WithNumber("days", mcplib.Description("summary: calendar days up to and including today, 1-366. Default 7.")),
		mcplib.WithString("from", mcplib.Description("summary: first local date, YYYY-MM-DD, instead of days. Requires to.")),
		mcplib.WithString("to", mcplib.Description("summary: last local date, YYYY-MM-DD, inclusive. Requires from.")),
		mcplib.WithString("group_by", mcplib.Enum(usageGroups...), mcplib.Description("summary: how to split rows. Default model.")),
		mcplib.WithNumber("limit", mcplib.Description("summary: maximum rows, 1-100. Default 10. Totals always cover every row."))),
		Handler: m.handleTool}}
}

var usageGroups = []string{string(db.UsageByModel), string(db.UsageByDay), string(db.UsageByProject)}

// usageArguments lists what each action accepts. Rejecting the rest keeps an
// ignored filter from returning figures for something else.
var usageArguments = map[string][]string{
	"help":    {},
	"summary": {"directory", "days", "from", "to", "group_by", "limit"},
	"quota":   {},
}

func (m *Module) handleTool(ctx context.Context, req mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
	action, err := req.RequireString("action")
	if err != nil {
		return mcplib.NewToolResultError("action is required"), nil
	}
	accepted, known := usageArguments[action]
	if !known {
		return mcplib.NewToolResultError("unknown action; use help, summary or quota"), nil
	}
	args := req.GetArguments()
	for _, name := range slices.Sorted(maps.Keys(args)) {
		switch {
		case name == "action" || name == "intent" || slices.Contains(accepted, name):
		case name == "remote_id" && args[name] == usageMachine:
		case name == "remote_id":
			return mcplib.NewToolResultError("usage covers this machine only; ask ocman on the remote machine for its usage"), nil
		default:
			return mcplib.NewToolResultError(name + " is not an input of action " + action), nil
		}
	}
	switch action {
	case "summary":
		return m.toolSummary(ctx, args), nil
	case "quota":
		return m.toolQuota(ctx), nil
	}
	return internalmcp.ToolResultJSON(usageHelp()), nil
}

type usageQuery struct {
	directory    string
	since, until time.Time // until is exclusive
	group        db.UsageGroup
	limit        int
}

func parseUsageQuery(args map[string]any, now time.Time) (usageQuery, error) {
	q := usageQuery{group: db.UsageByModel, limit: usageDefaultLimit}
	text := map[string]string{}
	for _, name := range []string{"directory", "from", "to", "group_by"} {
		if value, present := args[name]; present {
			s, ok := value.(string)
			if !ok || strings.TrimSpace(s) == "" {
				return q, fmt.Errorf("%s must be a non-empty string", name)
			}
			text[name] = strings.TrimSpace(s)
		}
	}
	number := func(name string, fallback, most int) (int, error) {
		value, present := args[name]
		if !present {
			return fallback, nil
		}
		n, ok := value.(float64)
		if !ok || n != math.Trunc(n) || n < 1 || n > float64(most) {
			return 0, fmt.Errorf("%s must be a whole number from 1 to %d", name, most)
		}
		return int(n), nil
	}
	var err error
	if q.limit, err = number("limit", usageDefaultLimit, usageMaxLimit); err != nil {
		return q, err
	}
	days, err := number("days", usageDefaultDays, usageMaxDays)
	if err != nil {
		return q, err
	}
	if group := text["group_by"]; group != "" {
		if !slices.Contains(usageGroups, group) {
			return q, fmt.Errorf("group_by must be %s", strings.Join(usageGroups, ", "))
		}
		q.group = db.UsageGroup(group)
	}
	if dir := text["directory"]; dir != "" {
		if !filepath.IsAbs(dir) {
			return q, fmt.Errorf("directory must be an absolute path")
		}
		q.directory = filepath.Clean(dir)
	}
	y, month, day := now.Local().Date()
	q.since, q.until = startOfDay(y, month, day+1-days), startOfDay(y, month, day+1)
	if text["from"] == "" && text["to"] == "" {
		return q, nil
	}
	if _, both := args["days"]; both {
		return q, fmt.Errorf("use either days or from and to")
	}
	from, fromErr := time.Parse(time.DateOnly, text["from"])
	to, toErr := time.Parse(time.DateOnly, text["to"])
	if fromErr != nil || toErr != nil {
		return q, fmt.Errorf("from and to must both be dates such as 2026-01-31")
	}
	if from.Year() <= 1970 {
		return q, fmt.Errorf("from must be after 1970")
	}
	if to.Before(from) || !to.Before(from.AddDate(0, 0, usageMaxDays)) {
		return q, fmt.Errorf("from and to must span 1 to %d days, with from first", usageMaxDays)
	}
	q.since = startOfDay(from.Date())
	q.until = startOfDay(to.Year(), to.Month(), to.Day()+1)
	return q, nil
}

// startOfDay returns midnight of a local date, or the first instant after it
// where daylight saving skips midnight. time.Date can name an hour of the day
// before instead.
func startOfDay(year int, month time.Month, day int) time.Time {
	at := time.Date(year, month, day, 0, 0, 0, 0, time.Local)
	if at.Hour() > 12 {
		_, at = at.ZoneBounds()
	}
	return at
}

type usageTokens struct {
	Input      int64 `json:"input"`
	Output     int64 `json:"output"`
	CacheRead  int64 `json:"cache_read"`
	CacheWrite int64 `json:"cache_write"`
}

type usageCost struct {
	Total     float64 `json:"total"`
	Reported  float64 `json:"reported"`
	Estimated float64 `json:"estimated"`
}

// usageUnknown counts what the figures beside it leave out.
type usageUnknown struct {
	RequestsWithoutTokens int   `json:"requests_without_tokens,omitempty"`
	RequestsWithoutCost   int   `json:"requests_without_cost,omitempty"`
	UnpricedTokens        int64 `json:"unpriced_tokens,omitempty"`
}

type usageFigures struct {
	Name     string        `json:"name,omitempty"`
	Sessions int           `json:"sessions"`
	Requests int           `json:"requests"`
	Tokens   *usageTokens  `json:"tokens"`
	CostUSD  *usageCost    `json:"cost_usd"`
	Unknown  *usageUnknown `json:"unknown,omitempty"`
}

type usageSummaryResult struct {
	Machine         string         `json:"machine"`
	Directory       string         `json:"directory,omitempty"`
	From            string         `json:"from"`
	To              string         `json:"to"`
	HistoryComplete bool           `json:"history_complete"`
	HistoryChecked  string         `json:"history_checked_at,omitempty"`
	Total           usageFigures   `json:"total"`
	GroupBy         db.UsageGroup  `json:"group_by"`
	Rows            []usageFigures `json:"rows"`
	RowsTotal       int            `json:"rows_total"`
}

func usageFiguresFrom(t db.UsageTotals) usageFigures {
	f := usageFigures{Name: t.Name, Sessions: t.Sessions, Requests: t.Requests}
	if t.Input != 0 || t.Output != 0 || t.CacheRead != 0 || t.CacheWrite != 0 {
		f.Tokens = &usageTokens{t.Input, t.Output, t.CacheRead, t.CacheWrite}
	}
	if t.ReportedCost > 0 || t.EstimatedCost > 0 {
		micros := func(usd float64) float64 { return math.Round(usd*1e6) / 1e6 }
		f.CostUSD = &usageCost{micros(t.ReportedCost + t.EstimatedCost), micros(t.ReportedCost), micros(t.EstimatedCost)}
	}
	if unknown := (usageUnknown{t.RequestsWithoutTokens, t.RequestsWithoutCost, t.UnpricedTokens}); unknown != (usageUnknown{}) {
		f.Unknown = &unknown
	}
	return f
}

func (m *Module) toolSummary(ctx context.Context, args map[string]any) *mcplib.CallToolResult {
	q, err := parseUsageQuery(args, m.now())
	if err != nil {
		return mcplib.NewToolResultError(err.Error())
	}
	var history *HistoryAnalytics
	if m.deps.HistoryAnalytics != nil {
		history = m.deps.HistoryAnalytics()
	}
	reader, release, reason := history.projection(ctx)
	if reader == nil {
		if ctx.Err() != nil {
			return usageCancelled()
		}
		log.WithContext(ctx).WithField("reason", reason).Warn("usage tool: history unavailable")
		return mcplib.NewToolResultError("usage history is unavailable (" + reason + "), so usage is unknown; retry later")
	}
	defer release()
	prices := m.prices
	if prices == nil {
		prices = pricing.Load()
	}
	opts := db.UsageSummaryOptions{Since: q.since.UnixMilli(), Until: q.until.UnixMilli(), Group: q.group, Pricing: prices, Project: state.ProjectRootForDirectory}
	if q.directory != "" {
		// Managed worktrees live beside the project, not below it.
		opts.Include = func(dir string) bool {
			return withinDirectory(dir, q.directory) || withinDirectory(state.ProjectRootForDirectory(dir), q.directory)
		}
	}
	total, rows, err := reader.GetUsageSummary(ctx, opts)
	if ctx.Err() != nil {
		return usageCancelled()
	}
	if err != nil {
		log.WithContext(ctx).WithError(err).Error("usage tool: summary read failed")
		return mcplib.NewToolResultError("could not read usage; retry later")
	}
	result := usageSummaryResult{
		Machine: usageMachine, Directory: q.directory, From: q.since.Format(time.RFC3339), To: q.until.Format(time.RFC3339),
		HistoryComplete: reason == "", Total: usageFiguresFrom(total), GroupBy: q.group, Rows: []usageFigures{}, RowsTotal: len(rows),
	}
	if history.CheckedAt != nil {
		if at := history.CheckedAt(); !at.IsZero() {
			result.HistoryChecked = at.UTC().Format(time.RFC3339)
		}
	}
	for _, row := range rows[:min(q.limit, len(rows))] {
		if row.Name == "" {
			row.Name = "unknown"
		}
		result.Rows = append(result.Rows, usageFiguresFrom(row))
	}
	return internalmcp.ToolResultJSON(result)
}

// usageCancelled answers an abandoned call, which is not a failure to log.
func usageCancelled() *mcplib.CallToolResult {
	return mcplib.NewToolResultError("request cancelled")
}

func withinDirectory(dir, root string) bool {
	return dir == root || strings.HasPrefix(dir, strings.TrimSuffix(root, "/")+"/")
}

type quotaWindow struct {
	Name             string   `json:"name"`
	UsedPercent      *float64 `json:"used_percent"`
	RemainingPercent *float64 `json:"remaining_percent"`
	ResetsAt         string   `json:"resets_at,omitempty"`
}

type quotaBudget struct {
	Name         string   `json:"name"`
	Description  string   `json:"description,omitempty"`
	LimitUSD     float64  `json:"limit_usd"`
	SpentUSD     *float64 `json:"spent_usd"`
	RemainingUSD *float64 `json:"remaining_usd"`
	ResetsAt     string   `json:"resets_at,omitempty"`
}

type quotaAccount struct {
	ID          string        `json:"id"`
	Name        string        `json:"name"`
	Platform    string        `json:"platform,omitempty"`
	Plan        string        `json:"plan,omitempty"`
	Status      string        `json:"status"`
	QuotaKnown  bool          `json:"quota_known"`
	RefreshedAt string        `json:"refreshed_at,omitempty"`
	AgeSeconds  *int64        `json:"age_seconds,omitempty"`
	Windows     []quotaWindow `json:"windows"`
	Budgets     []quotaBudget `json:"budgets,omitempty"`
}

func (m *Module) toolQuota(ctx context.Context) *mcplib.CallToolResult {
	usage, err := m.readSubscriptionUsage(ctx, nil)
	if ctx.Err() != nil {
		return usageCancelled()
	}
	if err != nil {
		log.WithContext(ctx).WithError(err).Error("usage tool: platform connections read failed")
		return mcplib.NewToolResultError("could not read accounts; retry later")
	}
	accounts := make([]quotaAccount, 0, len(usage.Providers))
	for i, provider := range usage.Providers {
		accounts = append(accounts, quotaAccountFrom(provider, fmt.Sprintf("account-%d", i+1), time.Now()))
	}
	return internalmcp.ToolResultJSON(map[string]any{"machine": usageMachine, "accounts": accounts})
}

func quotaAccountFrom(p subscriptionProviderUsage, fallbackID string, now time.Time) quotaAccount {
	id := withoutEmail(p.ID, fallbackID)
	a := quotaAccount{
		ID: id, Name: withoutEmail(p.Name, id), Platform: withoutEmail(p.PlatformName, ""), Plan: withoutEmail(p.Plan, ""),
		Status: p.Status, RefreshedAt: p.RefreshedAt, Windows: []quotaWindow{},
	}
	if at, err := time.Parse(time.RFC3339, p.RefreshedAt); err == nil {
		age := max(0, int64(now.Sub(at).Seconds()))
		a.AgeSeconds = &age
	}
	// A cached reading says nothing about a window that has reset since.
	current := func(resetsAt string) bool {
		at, err := time.Parse(time.RFC3339, resetsAt)
		return err != nil || at.After(now)
	}
	for _, w := range p.Windows {
		window := quotaWindow{Name: withoutEmail(w.Name, "window"), ResetsAt: w.ResetsAt}
		if current(w.ResetsAt) {
			remaining := 100 - w.UsedPercent
			window.UsedPercent, window.RemainingPercent, a.QuotaKnown = &w.UsedPercent, &remaining, true
		}
		a.Windows = append(a.Windows, window)
	}
	for _, b := range p.Budgets {
		budget := quotaBudget{Name: withoutEmail(b.Name, "budget"), Description: withoutEmail(b.Description, ""), LimitUSD: b.LimitUSD, ResetsAt: b.ResetsAt}
		if current(b.ResetsAt) {
			budget.SpentUSD, budget.RemainingUSD, a.QuotaKnown = &b.SpentUSD, &b.RemainingUSD, true
		}
		a.Budgets = append(a.Budgets, budget)
	}
	return a
}

var emailLike = regexp.MustCompile(`[^\s@]+@[^\s@]+`)

// withoutEmail replaces a label that holds an email address. People often name
// a connection after its login.
func withoutEmail(label, fallback string) string {
	if label == "" || emailLike.MatchString(label) {
		return fallback
	}
	return label
}

func usageHelp() map[string]any {
	return map[string]any{
		"actions": []string{"help", "summary", "quota"},
		"help":    map[string]any{"action": "Describes the actions, inputs and outputs.", "example": `{"action":"help"}`},
		"summary": map[string]any{
			"action":        "Adds up model usage in a period and splits it by model, day or project.",
			"required":      []string{},
			"optional":      []string{"directory", "days", "from", "to", "group_by", "limit"},
			"example":       `{"action":"summary","directory":"/absolute/project/path","days":7,"group_by":"day"}`,
			"output_schema": "{machine, directory, from, to, history_complete, history_checked_at, total: FIGURES, group_by, rows: [{name, ...FIGURES}], rows_total}; FIGURES = {sessions, requests, tokens: {input, output, cache_read, cache_write} | null, cost_usd: {total, reported, estimated} | null, unknown: {requests_without_tokens, requests_without_cost, unpriced_tokens}}",
		},
		"quota": map[string]any{
			"action":        "Lists each enabled account's subscription windows and budgets.",
			"required":      []string{},
			"optional":      []string{},
			"example":       `{"action":"quota"}`,
			"output_schema": "{machine, accounts: [{id, name, platform, plan, status, quota_known, refreshed_at, age_seconds, windows: [{name, used_percent, remaining_percent, resets_at}], budgets: [{name, description, limit_usd, spent_usd, remaining_usd, resets_at}]}]}",
		},
		"rules": []string{
			"figures cover this machine only (machine: local); sessions and accounts on remote machines are not included",
			"null means unknown or nothing recorded, never a measured zero; when unknown is present, the real tokens or cost are higher than shown",
			"cost_usd.reported comes from the platform; cost_usd.estimated is tokens at public API prices for requests without a reported cost, not what a subscription charges; a zero in either means that source covers none of the total",
			"unpriced_tokens have no known price and are missing from cost_usd",
			"days are calendar days in this machine's time zone; the from and to inputs are both inclusive dates, while the returned to is the exclusive end time",
			"directory includes subdirectories and managed worktrees; passing a worktree's own path covers only that worktree",
			"sessions counts sessions with a model request in the period, subagent sessions included; a session can appear in several rows, so do not add rows up",
			"side questions add tokens and cost but no session or request; hosted permission reviews are not included",
			"history_complete false means the history import is unfinished or partly failed, so figures may be too low",
			"rows are cut at limit; rows_total counts all of them and total covers them all",
			"quota readings are cached, usually for about a minute; age_seconds tells how long ago ocman read it; older Claude Code versions can report a window they observed earlier",
			"quota_known false means the remaining quota is unknown, not exhausted or unlimited; a window that reset after the reading has null percentages",
			"hosted permission review spend shown on the dashboard has no quota and is not listed",
			"status is ok, signed_out, unauthorized, or upstream_error when no reading is available yet",
			"accounts[].id is also the platform value other tools accept",
		},
		"limits": map[string]int{"default_days": usageDefaultDays, "maximum_days": usageMaxDays, "default_rows": usageDefaultLimit, "maximum_rows": usageMaxLimit},
		"errors": []string{"action is required", "unknown action", "<name> is not an input of action <action>", "invalid argument type, date or limit", "usage covers this machine only", "usage history is unavailable", "could not read usage or accounts"},
	}
}
