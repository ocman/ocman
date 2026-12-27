// Package rawhistory carries private replay inputs independently of display history.
package rawhistory

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"sync/atomic"
	"time"
)

const Window = 30 * 24 * time.Hour

type Snapshot struct {
	Format    string
	UpdatedAt int64
	GZIP      []byte
}

type captureKey struct{}

// Deferral postpones capture for one read. The source records whether it would
// have captured, so the caller can schedule a later read that does.
type Deferral struct{ skipped atomic.Bool }

func (d *Deferral) Skipped() bool { return d != nil && d.skipped.Load() }

func WithCapture(ctx context.Context) context.Context {
	return context.WithValue(ctx, captureKey{}, (*Deferral)(nil))
}

func WithDeferredCapture(ctx context.Context, d *Deferral) context.Context {
	return context.WithValue(ctx, captureKey{}, d)
}

// ShouldCapture reports whether the source must encode replay input now. When
// the caller deferred an otherwise eligible capture, it marks it as skipped.
func ShouldCapture(ctx context.Context, updatedAt int64) bool {
	deferral, enabled := ctx.Value(captureKey{}).(*Deferral)
	if !enabled || updatedAt <= time.Now().Add(-Window).UnixMilli() {
		return false
	}
	if deferral != nil {
		deferral.skipped.Store(true)
		return false
	}
	return true
}

func Encode(format string, updatedAt int64, write func(*gzip.Writer) error) (*Snapshot, error) {
	var buf bytes.Buffer
	w, err := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	if err != nil {
		return nil, err
	}
	if err := write(w); err != nil {
		_ = w.Close()
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return &Snapshot{Format: format, UpdatedAt: updatedAt, GZIP: buf.Bytes()}, nil
}

func EncodeJSON(format string, updatedAt int64, value any) (*Snapshot, error) {
	return Encode(format, updatedAt, func(w *gzip.Writer) error { return json.NewEncoder(w).Encode(value) })
}
