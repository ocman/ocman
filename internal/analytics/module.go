// Package analytics is the feature module for usage analytics: the Stats and
// Usage endpoints (/api/stats, /api/metrics*, /api/metric-logs,
// /api/analytics/*, /api/activity, /api/models, /api/hourly*,
// /api/permission-stats, /api/cost/calc), UI-usage recording, subscription
// usage, the read-only usage MCP tool, and the background work behind them:
// database-size and subscription sampling, the OTel stats gauges and the
// LLM-turn scanner.
//
// Queries stay in internal/db (OpenCode, read-only) and internal/state;
// the session snapshot and the server's own OTel instruments (HTTP, SSE,
// auto-archive, projects index) stay in core.
package analytics

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/telemetry"
)

// Deps is what the server supplies.
type Deps struct {
	// Platforms resolves the current registry, including adapters added later.
	Platforms func() []platforms.Platform
	// SubscriptionSources retains connection keys and current configured names.
	SubscriptionSources func(context.Context) ([]SubscriptionSource, error)
	// HistoryAnalytics is resolved per request so startup wiring can finish
	// before the module's lazy dependencies are used.
	HistoryAnalytics func() *HistoryAnalytics
	SessionOrigins   func(context.Context, [][3]string) (map[[3]string]string, error)
	SessionIdentity  func(context.Context, string, string) (string, error)
	// Store is ocman's state database; may be nil.
	Store *state.DB
	// RecordActivity credits new foreground usage without making network calls.
	RecordActivity func(context.Context)
	// Version is the build version reported by /api/stats, read per request.
	Version func() string
	// TypeSafeConfigured reports a keyed, hosted reviewer at request time.
	TypeSafeConfigured func(context.Context) (bool, error)
}

// Module owns the analytics routes, their caches and refresh workers.
type Module struct {
	deps Deps

	subscriptionCache subscriptionUsageCache

	// Test seams; nil means the database.
	helperCursor            int64 // side question usage already counted; used only by the LLM metrics loop
	getNewAssistantMessages func(context.Context, db.LLMMessageCursor) ([]db.LLMMessageRow, db.LLMMessageCursor, error)
	getStats                func(context.Context) (*db.Stats, error)
	now                     func() time.Time // clock of the LLM metrics loop and usage tool
	statsRefreshEvery       time.Duration
	subscriptionSampleEvery time.Duration
	prices                  db.CostCalculator // of the usage tool

	// statsSnapshot is the last good stats computation, read by the gauges.
	statsMu       sync.Mutex
	statsSnapshot *db.Stats
}

func NewModule(deps Deps) *Module {
	if deps.Version == nil {
		deps.Version = func() string { return "" }
	}
	return &Module{deps: deps, now: time.Now}
}

func (m *Module) Name() string { return "analytics" }

func (m *Module) Start(ctx context.Context) error {
	m.subscriptionCache.workers.Bind(ctx)
	return nil
}

// Routes keeps each route's method check ahead of its guard, as before the
// extraction.
func (m *Module) Routes(r module.Router) {
	data := m.analyticsRoute
	r.Handle("GET /api/stats", data(m.handleStats))
	r.Handle("GET /api/analytics/calendar", handleCalendar)
	r.Handle("GET /api/analytics/overview", data(m.handleAnalyticsOverview))
	r.Handle("GET /api/analytics/history-health", m.handleHistoryHealth)
	r.Handle("GET /api/analytics/session-concurrency", data(m.handleSessionConcurrency))
	r.Handle("GET /api/analytics/database-sizes", m.handleDatabaseSizes)
	r.Handle("GET /api/analytics/ui-usage", m.handleUIUsageDays)
	r.Handle("GET /api/analytics/agent-run-hours", data(m.handleAgentRunHours))
	r.Handle("POST /api/ui-usage", m.handleUIUsage)
	r.Local("GET /api/provider-usage", m.handleSubscriptionUsage)
	r.Local("GET /api/provider-usage/history", m.handleSubscriptionUsageHistory)
	r.Handle("GET /api/metrics", data(m.handleMetrics))
	r.Handle("GET /api/metrics/performance", data(m.handleMetricsPerformance))
	r.Handle("GET /api/metric-logs", data(m.handleMetricLogs))
	r.Handle("GET /api/permission-stats", m.handlePermissionStats)
	r.Handle("GET /api/activity", data(m.handleActivity))
	r.Handle("GET /api/models", data(m.handleModels))
	r.Handle("GET /api/hourly", data(m.handleHourly))
	r.Handle("GET /api/hourly-tokens", data(m.handleHourlyTokens))
	r.Handle("POST /api/cost/calc", m.handleCalcCost)
}

// Run samples database sizes and subscriptions, scans LLM turns when telemetry
// is on and serves the stats gauges, which refresh on the first collection.
// It returns once every worker has, so no query outlives the databases.
func (m *Module) Run(ctx context.Context) {
	if reg, err := m.registerStatsMetrics(ctx, telemetry.Meter()); err != nil {
		log.WithError(err).Warn("failed to register stats metrics")
	} else if reg != nil {
		defer func() { _ = reg.Unregister() }()
	}
	var workers sync.WaitGroup
	workers.Go(func() { m.runLLMMetricsLoop(ctx) })
	workers.Go(func() { m.runDatabaseSizeLoop(ctx) })
	workers.Go(func() { m.runSubscriptionUsageLoop(ctx) })
	workers.Wait()
	<-ctx.Done() // the gauges stay registered for the server's lifetime
}

// requireAnalytics rejects a missing scoped reader. Routes normally reject it
// in analyticsRoute before entering the handler.
func (m *Module) requireAnalytics(w http.ResponseWriter, r *http.Request) bool {
	if m.analyticsReader(r.Context()) == nil {
		http.Error(w, "conversation analytics unavailable", http.StatusServiceUnavailable)
		return false
	}
	return true
}

// sinceParam turns ?days= into a Unix-millisecond cutoff; 0 means no filter.
func sinceParam(r *http.Request) int64 {
	if v := strings.TrimSpace(r.URL.Query().Get("days")); v != "" && v != "0" {
		dayCount, err := strconv.ParseInt(v, 10, 64)
		if err == nil && dayCount > 0 {
			return time.Now().Add(-time.Duration(dayCount) * 24 * time.Hour).UnixMilli()
		}
	}
	return 0
}

// dirParam trims whitespace and one trailing slash from a ?dir= prefix filter.
func dirParam(r *http.Request) string {
	dir := strings.TrimSpace(r.URL.Query().Get("dir"))
	if len(dir) > 1 {
		dir = strings.TrimSuffix(dir, "/")
	}
	return dir
}
