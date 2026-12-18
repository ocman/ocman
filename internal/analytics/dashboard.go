package analytics

import (
	"net/http"
	"strings"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/pricing"
	"github.com/ocman/ocman/internal/state"
)

func handleCalendar(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteJSON(w, map[string]string{"today": time.Now().Format(time.DateOnly)})
}

func (m *Module) handleStats(w http.ResponseWriter, r *http.Request) {
	if !m.requireAnalytics(w, r) {
		return
	}
	stats, err := m.analyticsReader(r.Context()).GetStats(r.Context())
	if err != nil {
		httpx.ServerError(w, "fetching stats", err)
		return
	}
	stats.Version = m.deps.Version()
	httpx.WriteJSON(w, stats)
}

func (m *Module) handleMetrics(w http.ResponseWriter, r *http.Request) {
	if !m.requireAnalytics(w, r) {
		return
	}
	metrics, err := m.analyticsReader(r.Context()).GetMetricsDashboard(r.Context(), m.publicMetricsOptions(r))
	if err != nil {
		httpx.ServerError(w, "fetching metrics", err)
		return
	}
	httpx.WriteJSON(w, metrics)
}

func (m *Module) handleMetricsPerformance(w http.ResponseWriter, r *http.Request) {
	if !m.requireAnalytics(w, r) {
		return
	}
	metrics, err := m.analyticsReader(r.Context()).GetMetricsPerformance(r.Context(), m.publicMetricsOptions(r))
	if err != nil {
		httpx.ServerError(w, "fetching performance metrics", err)
		return
	}
	httpx.WriteJSON(w, metrics)
}

func (m *Module) handleMetricLogs(w http.ResponseWriter, r *http.Request) {
	if !m.requireAnalytics(w, r) {
		return
	}
	kind := db.MetricsLogKind(strings.TrimSpace(r.URL.Query().Get("kind")))
	if kind != db.MetricsLogRequests && kind != db.MetricsLogSessions && kind != db.MetricsLogProjects {
		http.Error(w, "kind must be request, session, or project", http.StatusBadRequest)
		return
	}
	opts := m.publicMetricsOptions(r)
	if kind == db.MetricsLogRequests {
		q := r.URL.Query()
		opts.Search = strings.TrimSpace(q.Get("search"))
		opts.Slowest = q.Get("order") == "duration"
		opts.ExactDir = q.Get("exactDir")
		opts.RequestID = q.Get("requestId")
		opts.PublicSession = q.Get("sessionId")
		if (opts.RequestID == "") != (opts.PublicSession == "") {
			http.Error(w, "requestId and sessionId must be supplied together", http.StatusBadRequest)
			return
		}
	}
	logs, err := m.analyticsReader(r.Context()).GetMetricsLog(r.Context(), opts, kind)
	if err != nil {
		httpx.ServerError(w, "fetching metric logs", err)
		return
	}
	httpx.WriteJSON(w, logs)
}

func metricsOptions(r *http.Request) db.MetricsDashboardOptions {
	since, until, dayCount := dateWindow(r)
	q := r.URL.Query()
	return db.MetricsDashboardOptions{
		Machine: q.Get("machineId"), IncludeRetries: q.Get("retries") == "1", Until: until, Group: q.Get("group"),
		AgentFilter:   strings.TrimSpace(r.URL.Query().Get("agent")),
		ModelFilter:   strings.TrimSpace(r.URL.Query().Get("model")),
		Since:         since,
		Days:          dayCount,
		RequestLimit:  httpx.QueryInt(r, "limit", 20),
		RequestOffset: httpx.QueryInt(r, "offset", 0),
		SessionLimit:  httpx.QueryInt(r, "sessionLimit", 20),
		SessionOffset: httpx.QueryInt(r, "sessionOffset", 0),
		ProjectLimit:  httpx.QueryInt(r, "projectLimit", 20),
		ProjectOffset: httpx.QueryInt(r, "projectOffset", 0),
		Pricing:       pricing.Load(),
		Dir:           dirParam(r),
	}
}

// handlePermissionStats folds a worktree ?dir= to its project root, so a
// project's managed worktrees count toward it.
func (m *Module) handlePermissionStats(w http.ResponseWriter, r *http.Request) {
	dir := dirParam(r)
	if dir != "" {
		dir = state.ProjectRootForDirectory(dir)
	}
	since, until, _ := dateWindow(r)
	stats, err := m.deps.Store.PermissionApprovalWindow(r.Context(), since, until, dir)
	if err != nil {
		httpx.ServerError(w, "fetching permission approval stats", err)
		return
	}
	httpx.WriteJSON(w, stats)
}

func (m *Module) handleActivity(w http.ResponseWriter, r *http.Request) {
	if !m.requireAnalytics(w, r) {
		return
	}
	model := strings.TrimSpace(r.URL.Query().Get("model"))
	activity, err := m.analyticsReader(r.Context()).GetDailyActivity(r.Context(), sinceParam(r), model, dirParam(r), strings.TrimSpace(r.URL.Query().Get("machineId")))
	if err != nil {
		httpx.ServerError(w, "fetching activity", err)
		return
	}
	httpx.WriteJSON(w, activity)
}

func (m *Module) handleModels(w http.ResponseWriter, r *http.Request) {
	if !m.requireAnalytics(w, r) {
		return
	}
	models, err := m.analyticsReader(r.Context()).GetModelUsage(r.Context(), sinceParam(r), dirParam(r))
	if err != nil {
		httpx.ServerError(w, "fetching model usage", err)
		return
	}
	httpx.WriteJSON(w, models)
}

func (m *Module) handleHourlyTokens(w http.ResponseWriter, r *http.Request) {
	if !m.requireAnalytics(w, r) {
		return
	}
	model := strings.TrimSpace(r.URL.Query().Get("model"))
	data, err := m.analyticsReader(r.Context()).GetHourlyTokensByModel(r.Context(), httpx.QueryInt(r, "days", 0), sinceParam(r), model, dirParam(r))
	if err != nil {
		httpx.ServerError(w, "fetching hourly tokens by model", err)
		return
	}
	httpx.WriteJSON(w, data)
}

func (m *Module) handleHourly(w http.ResponseWriter, r *http.Request) {
	if !m.requireAnalytics(w, r) {
		return
	}
	since, until, _ := dateWindow(r)
	hourly, err := m.analyticsReader(r.Context()).HourlyOrigins(r.Context(), since, until, dirParam(r), m.deps.SessionOrigins)
	if err != nil {
		httpx.ServerError(w, "fetching hourly activity", err)
		return
	}
	httpx.WriteJSON(w, hourly)
}

// handleCalcCost prices one turn's tokens from the public pricing table.
func (m *Module) handleCalcCost(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ModelID    string `json:"modelID"`
		Input      int64  `json:"input"`
		Output     int64  `json:"output"`
		CacheRead  int64  `json:"cacheRead"`
		CacheWrite int64  `json:"cacheWrite"`
	}
	if !httpx.ReadJSON(w, r, httpx.MaxRequestBody, &req) {
		return
	}
	table := pricing.Load()
	cost := table.CalcCost(req.ModelID, req.Input, req.Output, req.CacheRead, req.CacheWrite)
	price := table.Lookup(req.ModelID)
	known := price.InputPerToken != 0 || price.OutputPerToken != 0
	httpx.WriteJSON(w, map[string]interface{}{
		"cost":  cost,
		"known": known,
	})
}

func dateWindow(r *http.Request) (int64, int64, int) {
	dayCount := httpx.QueryInt(r, "days", 0)
	var since int64
	if dayCount > 0 {
		since = time.Now().Add(-time.Duration(dayCount) * 24 * time.Hour).UnixMilli()
	}
	q := r.URL.Query()
	var until int64
	if q.Has("from") || q.Has("to") {
		start, e1 := time.ParseInLocation(time.DateOnly, q.Get("from"), time.Local)
		end, e2 := time.ParseInLocation(time.DateOnly, q.Get("to"), time.Local)
		since, until, dayCount = start.UnixMilli(), end.AddDate(0, 0, 1).UnixMilli(), 0
		if e1 != nil || e2 != nil || since < 0 || until <= since {
			since, until = 1, 1
		}
	}
	return since, until, dayCount
}

func elapsedWindow(r *http.Request) (int64, int64) {
	since, until, _ := dateWindow(r)
	now := time.Now().UnixMilli()
	if until == 0 || until > now {
		until = now
	}
	return since, until
}
