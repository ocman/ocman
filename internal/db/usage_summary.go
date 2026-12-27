package db

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/ocman/ocman/internal/analyticsdata"
)

// UsageGroup selects how GetUsageSummary splits its rows.
type UsageGroup string

const (
	UsageByModel   UsageGroup = "model"
	UsageByDay     UsageGroup = "day"
	UsageByProject UsageGroup = "project"
)

// UsageSummaryOptions selects the requests GetUsageSummary adds up.
type UsageSummaryOptions struct {
	Since, Until int64 // milliseconds; Until is exclusive, zero for open-ended
	Group        UsageGroup
	Pricing      CostCalculator
	// Include selects session directories; nil includes all of them.
	Include func(directory string) bool
	// Project folds a session directory for UsageByProject; nil keeps it.
	Project func(directory string) string
}

// UsageTotals keeps reported and estimated cost apart, and counts what neither
// covers. Stored history holds missing usage as zero, so callers must not
// present a zero here as a measured zero.
type UsageTotals struct {
	Name                                 string
	Sessions, Requests                   int
	Input, Output, CacheRead, CacheWrite int64
	ReportedCost, EstimatedCost          float64
	// UnpricedTokens have no reported cost and no known price.
	UnpricedTokens int64
	// RequestsWithoutTokens recorded no token counts. RequestsWithoutCost is
	// the part of them that has no reported cost either.
	RequestsWithoutTokens, RequestsWithoutCost int

	sessions map[[2]string]struct{}
}

func (t *UsageTotals) add(g *dashboardGroup, pricing CostCalculator) {
	t.Requests += g.messages
	t.Input += g.in
	t.Output += g.out
	t.CacheRead += g.read
	t.CacheWrite += g.write
	t.ReportedCost += g.pricedCost
	// Price each token kind alone: a model can lack only its cache price.
	for i, n := range [4]int64{g.unpricedIn, g.unpricedOut, g.unpricedRead, g.unpricedWrite} {
		if n <= 0 {
			continue
		}
		var tokens [4]int64
		tokens[i] = n
		cost := 0.0
		if pricing != nil {
			cost = pricing.CalcCost(g.model, tokens[0], tokens[1], tokens[2], tokens[3])
		}
		if cost > 0 {
			t.EstimatedCost += cost
		} else {
			t.UnpricedTokens += n
		}
	}
	if g.helper {
		return // side questions cost tokens but are not requests or sessions
	}
	if t.sessions == nil {
		t.sessions = map[[2]string]struct{}{}
	}
	t.sessions[[2]string{g.instance, g.session}] = struct{}{}
	t.Sessions = len(t.sessions)
}

// GetUsageSummary adds up stored usage and splits it into rows: days newest
// first, other groups by cost and then tokens, highest first.
func (d *DB) GetUsageSummary(ctx context.Context, opts UsageSummaryOptions) (UsageTotals, []UsageTotals, error) {
	var total UsageTotals
	window := MetricsDashboardOptions{Since: opts.Since, Until: opts.Until}
	e, err := d.loadDashboard(ctx, window)
	if err != nil {
		return total, nil, err
	}
	rows := map[string]*UsageTotals{}
	row := func(directory, label, model string) *UsageTotals {
		name := model
		switch opts.Group {
		case UsageByDay:
			name = label
		case UsageByProject:
			name = directory
			if opts.Project != nil {
				name = opts.Project(directory)
			}
		}
		if rows[name] == nil {
			rows[name] = &UsageTotals{Name: name}
		}
		return rows[name]
	}
	included := func(directory string) bool { return opts.Include == nil || opts.Include(directory) }
	for i := range e.groups {
		g := &e.groups[i]
		if !included(g.directory) {
			continue
		}
		total.add(g, opts.Pricing)
		row(g.directory, g.label, g.model).add(g, opts.Pricing)
	}
	missing, err := d.missingUsage(ctx, e.window.ranges)
	if err != nil {
		return total, nil, err
	}
	for _, m := range missing {
		if !included(m.directory) {
			continue
		}
		for _, t := range []*UsageTotals{&total, row(m.directory, m.label, m.model)} {
			t.RequestsWithoutTokens += m.tokens
			t.RequestsWithoutCost += m.cost
		}
	}
	out := make([]UsageTotals, 0, len(rows))
	for _, r := range rows {
		out = append(out, *r)
	}
	slices.SortFunc(out, func(a, b UsageTotals) int {
		if opts.Group == UsageByDay {
			return strings.Compare(b.Name, a.Name)
		}
		return cmp.Or(
			cmp.Compare(b.ReportedCost+b.EstimatedCost, a.ReportedCost+a.EstimatedCost),
			cmp.Compare(b.Input+b.Output+b.CacheRead+b.CacheWrite, a.Input+a.Output+a.CacheRead+a.CacheWrite),
			strings.Compare(a.Name, b.Name))
	})
	return total, out, nil
}

type missingUsageRow struct {
	directory, label, model string
	tokens, cost            int
}

// missingUsage counts requests without token counts. Hourly summaries mix them
// with measured requests, so this reads the exact facts of the same ranges.
func (d *DB) missingUsage(ctx context.Context, ranges []labelRange) ([]missingUsageRow, error) {
	if len(ranges) == 0 {
		return nil, nil
	}
	raw, err := json.Marshal(rangesJSON(ranges))
	if err != nil {
		return nil, err
	}
	rows, err := d.reads().QueryContext(ctx, `SELECT s.directory,json_extract(r.value,'$[2]') k,f.provider,f.model,count(*),sum(f.cost<=0)
		FROM json_each(?) r CROSS JOIN history_fact f JOIN session s ON s.instance_id=f.instance_id AND s.id=f.session_id
		WHERE f.role='assistant' AND f.valid=1 AND f.instance_id NOT IN `+helperInstances+`
			AND f.time_created>=json_extract(r.value,'$[0]') AND f.time_created<json_extract(r.value,'$[1]')
			AND f.input_tokens=0 AND f.output_tokens=0 AND f.cache_read=0 AND f.cache_write=0
		GROUP BY s.directory,k,f.provider,f.model`, string(raw))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []missingUsageRow
	for rows.Next() {
		var m missingUsageRow
		var provider, model string
		if err := rows.Scan(&m.directory, &m.label, &provider, &model, &m.tokens, &m.cost); err != nil {
			return nil, err
		}
		m.model = analyticsdata.ModelKey(provider, strings.TrimSpace(model))
		out = append(out, m)
	}
	return out, rows.Err()
}
