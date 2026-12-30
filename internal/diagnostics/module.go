// Package diagnostics builds the report a user can download and attach to a bug
// report. It reads local state on request and never sends anything itself.
package diagnostics

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"strings"
	"time"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/telemetry"
)

// Remote is one configured remote machine. The report never shows its address
// or names: they are here to be masked wherever they appear.
type Remote struct {
	Enabled         bool
	Health          string
	ProtocolVersion int
	Address         string
	Names           []string
}

// Platform is one platform ID with its kind. The ID of a connection is opaque to
// anyone without the user's database.
type Platform struct{ ID, Kind, State string }

// Deps are read when a report is made, because most are set after startup.
type Deps struct {
	Version   func() string
	LogPath   func() string // "" when ocman logs to stderr only
	Started   time.Time
	Checks    func(context.Context) []hostsvc.DoctorCheck
	Platforms func(context.Context) ([]Platform, error)
	Remotes   func(context.Context) ([]Remote, error)
}

type Module struct{ deps Deps }

func NewModule(deps Deps) *Module { return &Module{deps: deps} }

func (*Module) Name() string { return "diagnostics" }

func (m *Module) Routes(r module.Router) {
	r.Handle("GET /api/diagnostics", m.handleReport)
}

func (m *Module) handleReport(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC()
	body := m.report(r.Context(), now, r.UserAgent())
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="ocman-diagnostics-`+now.Format("20060102-150405")+`.txt"`)
	w.Header().Set("Cache-Control", "no-store")
	if _, err := io.WriteString(w, body); err != nil {
		httpx.LogEntry(w).WithError(err).Debug("diagnostics report not delivered")
	}
}

func (m *Module) report(ctx context.Context, now time.Time, browser string) string {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }

	line("ocman diagnostics, %s", now.Format(time.RFC3339))
	line("Known credential formats were removed, but this file can still name projects,")
	line("sessions and machines. Read it before you share it.")

	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	line("\n== Application ==")
	line("version: %s", m.deps.Version())
	line("go: %s %s/%s", runtime.Version(), runtime.GOOS, runtime.GOARCH)
	line("uptime: %s", now.Sub(m.deps.Started).Round(time.Second))
	line("goroutines: %d", runtime.NumGoroutine())
	line("memory: %d MiB heap, %d MiB from the system", mem.HeapAlloc>>20, mem.Sys>>20)
	line("log level: %s", log.GetLevel())
	line("OpenTelemetry export: %t", telemetry.Enabled())
	line("browser: %s", browser)

	line("\n== Setup checks ==")
	for _, c := range m.deps.Checks(ctx) {
		state := "ok"
		if !c.OK {
			state = "FAILED"
		}
		line("%s: %s %s", c.Label, state, c.Detail)
	}

	line("\n== Platforms ==")
	known, err := m.deps.Platforms(ctx)
	if err != nil {
		line("connections could not be read, so some can be missing: %v", err)
	}
	for _, p := range known {
		line("%s (%s): %s", p.ID, p.Kind, p.State)
	}

	line("\n== Remote machines ==")
	remotes, err := m.deps.Remotes(ctx)
	if err != nil {
		line("could not be read, so the text below can name them: %v", err)
	}
	mask := remoteMask(remotes)
	for i, remote := range remotes {
		line("remote %d: enabled=%t health=%s protocol=%d", i+1, remote.Enabled, remote.Health, remote.ProtocolVersion)
	}

	path := m.deps.LogPath()
	if path == "" {
		line("\n== Log ==\nNo log file: ocman logs to stderr only.")
		return mask(redact(b.String()))
	}
	line("\n== Log: newest %d KiB of %s ==", maxLogBytes>>10, path)
	text, err := tailLog(path, maxLogBytes)
	if err != nil {
		line("could not be read: %v", err)
	}
	b.WriteString(nameConnections(text, known))
	return mask(redact(b.String()))
}
