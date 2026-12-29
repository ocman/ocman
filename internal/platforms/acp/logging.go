package acpexec

import (
	"context"
	"log/slog"

	log "github.com/sirupsen/logrus"
)

// sdkLogger sends the ACP SDK's diagnostics to logrus, so they reach the log
// file and OTel export. closing reports whether ocman itself ended the
// connection: the SDK logs that routine close like an unexpected one.
func sdkLogger(command string, closing func() bool) *slog.Logger {
	return slog.New(&sdkLogHandler{entry: log.WithField("command", command), closing: closing})
}

type sdkLogHandler struct {
	entry   *log.Entry
	closing func() bool
}

func (h *sdkLogHandler) Enabled(_ context.Context, level slog.Level) bool {
	return log.IsLevelEnabled(logrusLevel(level))
}

func (h *sdkLogHandler) Handle(_ context.Context, r slog.Record) error {
	fields := log.Fields{}
	r.Attrs(func(a slog.Attr) bool {
		addLogField(fields, a)
		return true
	})
	level := logrusLevel(r.Level)
	if level == log.InfoLevel && h.closing() {
		level = log.DebugLevel
	}
	h.entry.WithTime(r.Time).WithFields(fields).Log(level, "ACP: "+r.Message)
	return nil
}

func (h *sdkLogHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	fields := log.Fields{}
	for _, a := range attrs {
		addLogField(fields, a)
	}
	return &sdkLogHandler{entry: h.entry.WithFields(fields), closing: h.closing}
}

// WithGroup flattens groups; the SDK does not use them.
func (h *sdkLogHandler) WithGroup(string) slog.Handler { return h }

func addLogField(fields log.Fields, a slog.Attr) {
	switch a.Key {
	case "raw":
		// The whole wire message, which can contain prompts and replies.
		fields["raw_bytes"] = len(a.Value.String())
	case "err":
		fields[log.ErrorKey] = a.Value.Any()
	default:
		fields[a.Key] = a.Value.Any()
	}
}

func logrusLevel(level slog.Level) log.Level {
	switch {
	case level >= slog.LevelError:
		return log.ErrorLevel
	case level >= slog.LevelWarn:
		return log.WarnLevel
	case level >= slog.LevelInfo:
		return log.InfoLevel
	default:
		return log.DebugLevel
	}
}
