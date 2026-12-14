package statev2

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestFailedShellRetention(t *testing.T) {
	d := openTestDB(t)
	b := fixture("first")
	b.Checkpoint = nil
	b.Parts[0] = Part{ID: "failed", MessageID: "message", Kind: "tool", Extensions: json.RawMessage(`{"tool":"bash","state":{"status":"error","input":{"command":"false"},"error":"` + strings.Repeat("failure log", 1024) + `"}}`)}
	commit(t, d, b)
	if _, err := d.SweepToolHistory(t.Context(), time.Now()); err != nil {
		t.Fatal(err)
	}
	b.ExpectedRevision = 1
	commit(t, d, b)
	got := string(read(t, d, b.Session.Key).Parts[0].Extensions)
	if strings.Contains(got, "failure log") || !strings.Contains(got, `"status":"error"`) || !strings.Contains(got, `"ocmanOutputExpired":true`) {
		t.Fatal("failed shell did not retain only the archived failure summary")
	}
}

func TestToolHistoryRetention(t *testing.T) {
	d := openTestDB(t)
	now := time.Now()
	b := fixture("first")
	b.Checkpoint = nil
	raw := `{"tool":"bash","callID":"call","state":{"input":{"command":"ls","patch":"secret"},"status":"completed","output":"secret","metadata":{"filediff":"secret","output":"secret"}}}`
	b.Parts = append(b.Parts, Part{ID: "shell", Position: 1, MessageID: "message", Kind: "tool", Extensions: json.RawMessage(raw)})
	commit(t, d, b)
	recent := b
	recent.Session.SessionID = "recent"
	recent.Session.UpdatedAt = now.UnixMilli()
	commit(t, d, recent)
	tx, err := d.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	result, err := d.SweepToolHistory(t.Context(), now)
	_ = tx.Rollback()
	if err != nil || !result.Pending || !result.Yielded || result.Tools != 0 {
		t.Fatalf("busy writer: %+v %v", result, err)
	}
	result, err = d.SweepToolHistory(t.Context(), now)
	if err != nil || result.Pending || result.Tools != 1 || result.Bytes <= 0 {
		t.Fatalf("sweep: %+v %v", result, err)
	}
	if got := string(read(t, d, recent.Session.Key).Parts[1].Extensions); got != raw {
		t.Fatal("recent session changed")
	}
	check := func() {
		parts := read(t, d, b.Session.Key).Parts
		ext := string(parts[1].Extensions)
		if parts[0].Text != "retained content" || strings.Contains(ext, "secret") || !strings.Contains(ext, `"command":"ls"`) || !strings.Contains(ext, `"ocmanOutputExpired":true`) {
			t.Fatalf("invalid archive: %s", ext)
		}
	}
	check()
	b.ExpectedRevision = 1
	commit(t, d, b)
	check()
	for _, changed := range []string{strings.Replace(raw, "bash", "question", 1), strings.Replace(raw, "completed", "running", 1), `{}`} {
		if archiveTool([]byte(changed)) != "" {
			t.Fatal("unexpected archive")
		}
	}
}

func TestToolSweepYieldsMidSlice(t *testing.T) {
	for _, mode := range []string{"busy during read", "queued during batch"} {
		t.Run(mode, func(t *testing.T) {
			d := openTestDB(t)
			now := time.Now()
			b := fixture("first")
			for i := 1; i <= 33; i++ {
				b.Parts = append(b.Parts, Part{ID: fmt.Sprint(i), MessageID: "message", Kind: "tool", Extensions: json.RawMessage(`{"tool":"bash","state":{"status":"completed","output":"` + strings.Repeat("a", 100) + `"}}`)})
			}
			commit(t, d, b)
			calls := 0
			step := func(ctx context.Context, p *rawSweepProgress, at time.Time) (RawHistorySweep, error) {
				calls++
				if mode == "busy during read" && calls == 1 {
					return d.toolSweepPage(ctx, p, at)
				}
				// Acquire the sole writer after the loop's admission check.
				conn, err := d.db.Conn(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if mode == "busy during read" {
					defer conn.Close()
					return d.toolSweepPage(ctx, p, at)
				}
				// A second request must queue before the loop checks WaitCount.
				wait, cancel := context.WithTimeout(ctx, 10*time.Millisecond)
				defer cancel()
				_, err = d.db.ExecContext(wait, "SELECT 1")
				_ = conn.Close()
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("waiting writer: %v", err)
				}
				return d.toolSweepPage(ctx, p, at)
			}
			result, err := d.runSweep(t.Context(), now, 3, 1, `SELECT cutoff,after_row,last_row,next_run FROM tool_sweep_progress WHERE id=1`, `SELECT COALESCE(max(rowid),0) FROM part`, step)
			if err != nil || !result.Pending || !result.Yielded || result.Tools != 32 || calls > 2 {
				t.Fatalf("after contention: %+v, calls=%d, err=%v", result, calls, err)
			}
			var cursor int64
			if err := d.reader().QueryRow(`SELECT after_row FROM tool_sweep_progress WHERE id=1`).Scan(&cursor); err != nil || cursor != 33 {
				t.Fatalf("cursor=%d err=%v", cursor, err)
			}
			if r, err := d.SweepToolHistory(t.Context(), now); err != nil || r.Pending || r.Yielded || r.Tools != 1 {
				t.Fatalf("resume: %+v %v", r, err)
			}
		})
	}
}

func TestToolSweepResumeAndReclaim(t *testing.T) {
	d := openTestDB(t)
	now := time.Now()
	b := fixture("first")
	for i := 1; i <= 2; i++ {
		b.Parts = append(b.Parts, Part{ID: fmt.Sprint(i), MessageID: "message", Kind: "tool", Extensions: json.RawMessage(`{"tool":"edit","state":{"status":"completed","output":"` + strings.Repeat("a", 530000) + `"}}`)})
	}
	commit(t, d, b)
	p := rawSweepProgress{last: 3, cutoff: rawHistoryCutoff(now)}
	if r, err := d.toolSweepPage(t.Context(), &p, now); err != nil || r.Tools != 1 || p.after != 2 {
		t.Fatalf("page %+v %v", r, err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(d.path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if r, err := reopened.SweepToolHistory(t.Context(), now); err != nil || r.Tools != 1 || r.Pending {
		t.Fatalf("resume %+v %v", r, err)
	}
	pages := func() int {
		var n int
		if err := reopened.db.QueryRow("PRAGMA page_count").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := pages()
	if err := reopened.ReclaimFreePages(t.Context()); err != nil || pages() >= before {
		t.Fatalf("reclamation: %v, %d -> %d", err, before, pages())
	}
}
