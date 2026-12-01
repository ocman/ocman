package app

import (
	"context"
	"fmt"
	"time"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/otelsettings"
	"github.com/ocman/ocman/internal/startup"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/telemetry"
)

func telemetryStartupError(err error, guiMode bool) error {
	if guiMode {
		return err
	}
	return &startup.ExitError{Err: err}
}

type telemetryStartup struct {
	start    func(context.Context, bool) (telemetry.ShutdownFunc, error)
	shutdown telemetry.ShutdownFunc
}

func (t *telemetryStartup) init(ctx context.Context, db *state.DB) error {
	// An in-process backend reload must not replace the global providers or
	// register duplicate log hooks. Only a full process restart changes export.
	if t.shutdown != nil {
		return nil
	}
	allowed, err := otelsettings.Allowed(ctx, db)
	if err != nil {
		log.WithError(err).Warn("Could not read OpenTelemetry preference; export disabled")
	}
	shutdown, err := t.start(ctx, allowed)
	if err != nil {
		return fmt.Errorf("initialising telemetry: %w", err)
	}
	t.shutdown = shutdown
	return nil
}

func (t *telemetryStartup) close() {
	if t.shutdown == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := t.shutdown(ctx); err != nil {
		log.WithError(err).Warn("OTel shutdown error")
	}
}
