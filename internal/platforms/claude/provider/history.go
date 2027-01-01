package claudeprovider

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/rawhistory"
)

// HistoryReader borrows the browsing supervisor's index. It never creates a
// second index writer or calls the live/session lifecycle handlers.
type HistoryReader struct {
	index *Index
	live  *live
}

func (h *HistoryReader) Inventory(ctx context.Context) ([]db.HistoryEntry, error) {
	x := h.index
	if err := lockHistory(ctx, x); err != nil {
		return nil, err
	}
	defer x.mu.Unlock()
	if _, err := os.Stat(x.projects); err != nil {
		return nil, err // a missing source root is not an authoritative empty inventory
	}
	// Only a scan that just succeeded makes the cached rows authoritative;
	// unchanged transcripts are only stat'ed.
	if err := x.sync(ctx); err != nil {
		return nil, err
	}
	// Newest first, so the sessions a user is most likely to resume import first.
	entries, err := x.query(ctx, "1=1 ORDER BY mtime DESC, id")
	if err != nil {
		return nil, err
	}
	out := make([]db.HistoryEntry, 0, len(entries))
	for _, e := range entries {
		out = append(out, db.HistoryEntry{ID: e.ID, Version: historyVersion(e)})
	}
	return out, nil
}

// historyProjection is the revision of the Claude conversion. Bump it when
// converted history changes for an unchanged transcript: the new source version
// and the invalidated resume cursors make ingestion re-read every session in full.
const historyProjection = 3

// historyVersion also moves when a workflow agent appears or its label changes:
// both change converted history without touching the transcript.
func historyVersion(e *entry) string {
	version := transcriptVersion(e.Mtime, e.Size)
	if e.WorkflowAgents != "" || e.Label != "" {
		hash := sha256.Sum256([]byte(e.Label + "\x00" + e.Phase + "\x00" + e.WorkflowAgents))
		version += ":w" + hex.EncodeToString(hash[:8])
	}
	return version
}

func transcriptVersion(mtime, size int64) string {
	return fmt.Sprintf("p%d:%d:%d", historyProjection, mtime, size)
}

func (h *HistoryReader) Snapshot(ctx context.Context, id string) (*db.HistorySnapshot, error) {
	return h.snapshot(ctx, id, nil)
}

func (h *HistoryReader) snapshot(ctx context.Context, id string, resume *transcriptCursor) (*db.HistorySnapshot, error) {
	title := h.pendingTitle(id) // before the index lock, so the two never nest
	x := h.index
	if err := lockHistory(ctx, x); err != nil {
		return nil, err
	}
	defer x.mu.Unlock()
	e, err := x.get(ctx, id)
	if err != nil {
		return nil, err
	}
	if e == nil {
		return nil, sql.ErrNoRows
	}
	// Session-specific journal updates must not require a source-wide inventory
	// just to refresh the index entry for this transcript.
	if resume != nil {
		st, err := os.Stat(e.Path)
		if err != nil {
			return nil, err
		}
		if st.ModTime().UnixNano() != e.Mtime || st.Size() != e.Size {
			if err := x.index(ctx, e.Path); err != nil {
				return nil, err
			}
			if err := x.link(ctx, e.RootID); err != nil {
				return nil, err
			}
			e, err = x.get(ctx, id)
			if err != nil {
				return nil, err
			}
			if e == nil {
				return nil, sql.ErrNoRows
			}
		}
	}
	f, err := os.Open(e.Path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if before.ModTime().UnixNano() != e.Mtime || before.Size() != e.Size {
		return nil, db.ErrHistoryChanged
	}
	children, err := x.children(ctx, id)
	if err != nil {
		return nil, err
	}
	start, position := int64(0), int64(0)
	prefix := newPrefixHasher(f)
	partial := resume != nil && resume.valid(prefix, before, e, children)
	if partial {
		start, position = resume.Offset, resume.Position
		if resume.Size == before.Size() && resume.Mtime == before.ModTime().UnixNano() {
			start, position = e.End, int64(e.Messages)
		}
	}
	c := &Converter{SessionID: id, Children: children, Messages: []db.Message{}, Parts: []db.Part{}}
	reader := bufio.NewReaderSize(historyContextReader{ctx: ctx, reader: io.NewSectionReader(f, start, e.End-start)}, 64<<10)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		raw, err := reader.ReadBytes('\n')
		if err != nil && err != io.EOF {
			return nil, err
		}
		if len(bytes.TrimSpace(raw)) > 0 {
			if err := c.AddChecked(raw); err != nil {
				return nil, fmt.Errorf("session %s: %w", id, err)
			}
		}
		if err == io.EOF {
			break
		}
	}
	c.Finish()
	// Compute the cursor inside the same before/after consistency window.
	snapshot := &db.HistorySnapshot{Session: e.session(time.Time{}), InferredStatus: db.SessionStatus(e.Inferred), Messages: c.Messages, Parts: c.Parts, Version: historyVersion(e),
		Subagent: e.ID != e.RootID, Partial: partial, MessageOffset: position}
	if title != "" {
		snapshot.Session.Title = title
	}
	if updated := snapshot.Session.TimeUpdated; rawhistory.ShouldCapture(ctx, updated) && e.End > 0 {
		snapshot.RawReplay, err = rawhistory.Encode(replayFormat, updated, func(w *gzip.Writer) error {
			// The first line carries conversion context. Remaining bytes are the exact transcript.
			if err := json.NewEncoder(w).Encode(children); err != nil {
				return err
			}
			_, err := io.Copy(w, historyContextReader{ctx: ctx, reader: io.NewSectionReader(f, 0, e.End)})
			return err
		})
		if err != nil {
			return nil, err
		}
	}
	if resume != nil {
		snapshot.SourceCursor, err = h.nextCursor(ctx, prefix, before, e, children, title)
		x.hashedBytes.Add(prefix.read)
		if err != nil {
			return nil, err
		}
	}
	after, err := os.Stat(e.Path)
	if err != nil {
		return nil, err
	}
	if !os.SameFile(before, after) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		return nil, db.ErrHistoryChanged
	}
	return snapshot, nil
}

// pendingTitle returns a rename the transcript does not contain yet, because
// the CLI is still writing it.
func (h *HistoryReader) pendingTitle(id string) string {
	if h.live == nil {
		return ""
	}
	if o, ok := h.live.ownedSession(id); ok && o.TitlePending {
		return o.Title
	}
	return ""
}

func lockHistory(ctx context.Context, index *Index) error {
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if index.mu.TryLock() {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

type historyContextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r historyContextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}
