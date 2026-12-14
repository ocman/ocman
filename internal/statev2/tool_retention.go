package statev2

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

const toolSweepSchema = `CREATE TABLE IF NOT EXISTS tool_sweep_progress (
 id INTEGER PRIMARY KEY CHECK(id=1), cutoff INTEGER NOT NULL, after_row INTEGER NOT NULL,
 last_row INTEGER NOT NULL, next_run INTEGER NOT NULL)`

// SweepToolHistory shares the replay sweep's scheduling limits but advances
// independently, even when replay cleanup has finished for the day.
func (d *DB) SweepToolHistory(ctx context.Context, now time.Time) (RawHistorySweep, error) {
	return d.runSweep(ctx, now, 0, 1, `SELECT cutoff,after_row,last_row,next_run FROM tool_sweep_progress WHERE id=1`, `SELECT COALESCE(max(rowid),0) FROM part`, d.toolSweepPage)
}

type toolUpdate struct {
	row, revision                  int64
	instance, session, message, id string
	size                           int
	summary                        string
}

// Read and parse payloads off the writer. CROSS JOIN keeps the bounded part
// rowid range on the outside of the loop, even on an unanalyzed database.
func (d *DB) toolCandidates(ctx context.Context, p rawSweepProgress) ([]toolUpdate, int64, error) {
	through := min(p.last, p.after+512)
	rows, err := d.reader().QueryContext(ctx, `SELECT p.rowid,s.revision,p.instance_id,p.session_id,p.message_id,p.id,p.extensions
 FROM part p CROSS JOIN session s ON s.instance_id=p.instance_id AND s.id=p.session_id
 WHERE p.rowid>? AND p.rowid<=? AND p.kind='tool' AND s.updated_at>0 AND s.updated_at<?
 AND s.created_at<? AND p.created_at<? ORDER BY p.rowid`, p.after, through, p.cutoff, p.cutoff, p.cutoff)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var updates []toolUpdate
	budget := 512 << 10
	for rows.Next() {
		var u toolUpdate
		var raw []byte
		if err := rows.Scan(&u.row, &u.revision, &u.instance, &u.session, &u.message, &u.id, &raw); err != nil {
			return nil, 0, err
		}
		u.size = len(raw)
		u.summary = archiveTool(raw)
		if u.summary != "" {
			updates = append(updates, u)
		}
		budget -= u.size
		if budget <= 0 || len(updates) >= 32 {
			through = u.row
			break
		}
	}
	return updates, through, rows.Err()
}

func archiveTool(raw []byte) string {
	var part, state, input map[string]json.RawMessage
	if json.Unmarshal(raw, &part) != nil || json.Unmarshal(part["state"], &state) != nil {
		return ""
	}
	// Other tools can carry conversation content such as question answers,
	// subagent links or interactive artifacts in their results.
	var name string
	if json.Unmarshal(part["tool"], &name) != nil {
		return ""
	}
	switch strings.TrimPrefix(strings.ToLower(name), "mcp_") {
	case "bash", "shell", "exec_command", "read", "grep", "glob", "edit", "write", "apply_patch", "patch", "multiedit", "webfetch", "websearch":
	default:
		return ""
	}
	switch string(state["status"]) {
	case `"completed"`, `"error"`:
	default:
		return ""
	}
	if json.Unmarshal(state["input"], &input) == nil && input != nil {
		for k, v := range input {
			switch k {
			case "command", "cmd", "path", "file", "filePath", "file_path", "description", "pattern":
				if len(v) <= 1024 {
					continue
				}
			}
			delete(input, k)
		}
		state["input"], _ = json.Marshal(input)
	}
	delete(state, "output")
	// Failed commands can store the entire command log here instead.
	delete(state, "error")
	delete(state, "raw")
	delete(state, "attachments")
	delete(part, "diff")
	state["metadata"] = json.RawMessage(`{"ocmanOutputExpired":true}`)
	part["state"], _ = json.Marshal(state)
	result, _ := json.Marshal(part)
	if len(result) >= len(raw) {
		return ""
	}
	return string(result)
}

func (d *DB) toolSweepPage(ctx context.Context, p *rawSweepProgress, now time.Time) (RawHistorySweep, error) {
	var result RawHistorySweep
	updates, through, err := d.toolCandidates(ctx, *p)
	if err != nil {
		return result, err
	}
	if d.db.Stats().InUse != 0 {
		return RawHistorySweep{Yielded: true}, nil
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer func() { _ = tx.Rollback() }()
	// A resumed session or a replaced row must win over the reader snapshot.
	for _, u := range updates {
		r, err := tx.ExecContext(ctx, `UPDATE part SET extensions=? WHERE rowid=? AND instance_id=? AND session_id=? AND message_id=? AND id=?
  AND EXISTS(SELECT 1 FROM session WHERE instance_id=? AND id=? AND revision=? AND updated_at>0 AND updated_at<?)`, u.summary, u.row, u.instance, u.session, u.message, u.id, u.instance, u.session, u.revision, p.cutoff)
		if err != nil {
			return result, err
		}
		n, err := r.RowsAffected()
		if err != nil {
			return result, err
		}
		result.Tools += n
		result.Bytes += n * int64(u.size-len(u.summary))
	}
	var next int64
	if through >= p.last {
		next = now.Add(24 * time.Hour).UnixMilli()
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO tool_sweep_progress(id,cutoff,after_row,last_row,next_run) VALUES(1,?,?,?,?)`, p.cutoff, through, p.last, next); err != nil {
		return result, err
	}
	if err := tx.Commit(); err != nil {
		return result, err
	}
	p.after, p.nextRun = through, next
	return result, nil
}

// ReclaimFreePages never changes the database format. Older stores without
// incremental vacuum can still reuse the space on their next writes.
func (d *DB) ReclaimFreePages(ctx context.Context) error {
	var mode int
	if err := d.reader().QueryRowContext(ctx, "PRAGMA auto_vacuum").Scan(&mode); err != nil || mode != 2 {
		return err
	}
	for range 64 {
		if d.db.Stats().InUse != 0 {
			return nil
		}
		var free int
		if err := d.reader().QueryRowContext(ctx, "PRAGMA freelist_count").Scan(&free); err != nil || free < 64 {
			return err
		}
		if _, err := d.db.ExecContext(ctx, "PRAGMA incremental_vacuum(64)"); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
	return nil
}
