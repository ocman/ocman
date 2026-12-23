package platformsettings

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
	"github.com/ocman/ocman/internal/tasksvc"
)

// tryReload makes one unobserved attempt, as Run does on each tick.
func (m *Module) tryReload(ctx context.Context) bool {
	admitted, ready := m.readyToReload(ctx)
	return ready && m.reloadIfUnchanged(admitted)
}

// runLoop is a running reload loop observed by the real task manager, with a
// trigger counting every row written to background_task.
type runLoop struct {
	*testing.T
	m       *Module
	store   *state.DB
	tasks   *tasksvc.Manager
	cancel  context.CancelFunc
	done    chan struct{}
	idle    atomic.Bool
	reloads atomic.Int32
}

// startLoop must run inside a synctest bubble. Like the app, its reload cancels
// the context that Run was given.
func startLoop(t *testing.T) *runLoop {
	t.Helper()
	store := statetest.Open(t, tasksvc.Schema)
	for _, query := range []string{
		`CREATE TABLE receipt_writes(n INTEGER)`,
		`CREATE TRIGGER receipt_insert AFTER INSERT ON background_task BEGIN INSERT INTO receipt_writes VALUES(1); END`,
		`CREATE TRIGGER receipt_update AFTER UPDATE ON background_task BEGIN INSERT INTO receipt_writes VALUES(1); END`,
	} {
		if _, err := store.SQL().ExecContext(t.Context(), query); err != nil {
			t.Fatal(err)
		}
	}
	tasks := tasksvc.New(store, 1)
	if err := tasks.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tasks.Stop)
	ctx, cancel := context.WithCancel(module.WithScheduleObserver(t.Context(), tasks))
	l := &runLoop{T: t, m: New(store), store: store, tasks: tasks, cancel: cancel, done: make(chan struct{})}
	l.idle.Store(true)
	l.m.Configure(func() { l.reloads.Add(1); cancel() }, []string{"opencode"}, func(context.Context) (bool, error) { return l.idle.Load(), nil })
	go func() { defer close(l.done); l.m.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-l.done })
	return l
}

func (l *runLoop) save(enabled string) {
	l.Helper()
	w := httptest.NewRecorder()
	l.m.settings(w, httptest.NewRequest(http.MethodPost, "/api/settings/platforms", strings.NewReader(`{"enabled":["`+enabled+`"]}`)))
	if w.Code != http.StatusOK {
		l.Fatalf("save: %d %s", w.Code, w.Body.String())
	}
}

func (l *runLoop) exec(query string) {
	l.Helper()
	if _, err := l.store.SQL().ExecContext(l.Context(), query); err != nil {
		l.Fatal(err)
	}
}

func (l *runLoop) writes() int {
	l.Helper()
	var n int
	if err := l.store.SQL().QueryRowContext(l.Context(), `SELECT count(*) FROM receipt_writes`).Scan(&n); err != nil {
		l.Fatal(err)
	}
	return n
}

func (l *runLoop) receipt() tasksvc.Task {
	l.Helper()
	rows, err := l.tasks.List(l.Context(), "", "schedule.platform-reload", 10)
	if err != nil || len(rows) != 1 || rows[0].Schedule == nil {
		l.Fatalf("receipt: %+v %v", rows, err)
	}
	return rows[0]
}

func (l *runLoop) wait(d time.Duration) {
	time.Sleep(d)
	synctest.Wait()
}

// wantReloaded checks the loop reloaded once, returned and left a finished receipt.
func (l *runLoop) wantReloaded() {
	l.Helper()
	select {
	case <-l.done:
	default:
		l.Fatal("loop kept running after its reload")
	}
	if n := l.reloads.Load(); n != 1 {
		l.Fatalf("reloads: %d", n)
	}
	row := l.receipt()
	if row.Status != tasksvc.Succeeded || row.Error != "" || row.Schedule.NextRunAt != 0 {
		l.Fatalf("finished reload receipt: %+v %+v", row, row.Schedule)
	}
}

func TestIdleLoopWritesNoReceipts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := startLoop(t)
		l.wait(time.Minute + time.Millisecond)
		if n := l.writes(); n != 0 {
			t.Fatalf("idle loop wrote background_task %d times", n)
		}
		l.cancel()
		synctest.Wait()
		select {
		case <-l.done:
		default:
			t.Fatal("idle loop ignored shutdown")
		}
		if n, reloads := l.writes(), l.reloads.Load(); n != 0 || reloads != 0 {
			t.Fatalf("shutdown wrote %d times, reloaded %d times", n, reloads)
		}
	})
}

func TestPendingReloadRunsWithinOneInterval(t *testing.T) {
	for name, request := range map[string]func(*runLoop){
		"settings change": func(l *runLoop) { l.save("claudecode") },
		"recovery":        func(l *runLoop) { l.m.RequestRecoveryReload() },
		"connection":      func(l *runLoop) { l.m.RequestConnectionReload("cnx_one") },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				l := startLoop(t)
				l.wait(10*time.Second + time.Millisecond)
				request(l)
				l.wait(time.Second)
				l.wantReloaded()
				if runs := l.receipt().Schedule.Runs; runs != 1 {
					t.Fatalf("counted %d runs for one attempt", runs)
				}
			})
		})
	}
}

func TestPendingReloadRetriesUntilIdle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := startLoop(t)
		l.idle.Store(false)
		l.save("claudecode")
		l.wait(5*time.Second + time.Millisecond)
		row := l.receipt()
		if l.reloads.Load() != 0 || row.Schedule.Runs != 5 || row.Schedule.NextRunAt == 0 {
			t.Fatalf("busy: %d reloads, %+v", l.reloads.Load(), row.Schedule)
		}
		if row.Schedule.Trigger != "when a platform reload is requested" {
			t.Fatalf("trigger: %q", row.Schedule.Trigger)
		}
		l.idle.Store(true)
		l.wait(time.Second)
		l.wantReloaded()
	})
}

// Restoring the running selection cancels a pending reload. Its last receipt
// must not keep promising a next check, and the loop must go quiet again.
func TestCancelledReloadClearsNextCheckAndGoesQuiet(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := startLoop(t)
		l.idle.Store(false)
		l.save("claudecode")
		l.wait(2*time.Second + time.Millisecond)
		l.save("opencode")
		l.wait(time.Second)
		if row := l.receipt(); row.Schedule.NextRunAt != 0 || row.Schedule.Runs != 2 {
			t.Fatalf("cancelled reload: %+v", row.Schedule)
		}
		before := l.writes()
		l.wait(time.Minute)
		if n := l.writes() - before; n != 0 || l.reloads.Load() != 0 {
			t.Fatalf("cancelled reload wrote %d times, reloaded %d times", n, l.reloads.Load())
		}
		l.cancel()
		<-l.done
		if n := l.writes() - before; n != 0 {
			t.Fatalf("idle shutdown rewrote a cleared receipt %d times", n)
		}
	})
}

func TestCancelledReloadRetriesClearingNextCheck(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := startLoop(t)
		l.idle.Store(false)
		l.save("claudecode")
		l.wait(time.Second + time.Millisecond)
		l.exec(`CREATE TRIGGER refuse BEFORE UPDATE ON background_task BEGIN SELECT RAISE(ABORT, 'refused'); END`)
		l.save("opencode")
		l.wait(time.Second)
		if l.receipt().Schedule.NextRunAt == 0 {
			t.Fatal("refused write cleared the hint")
		}
		l.exec(`DROP TRIGGER refuse`)
		l.wait(time.Second)
		if next := l.receipt().Schedule.NextRunAt; next != 0 {
			t.Fatalf("stale next check: %d", next)
		}
	})
}

func TestShutdownWhileReloadWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := startLoop(t)
		l.idle.Store(false)
		l.save("claudecode")
		l.wait(2*time.Second + time.Millisecond)
		l.cancel()
		synctest.Wait()
		select {
		case <-l.done:
		default:
			t.Fatal("waiting loop ignored shutdown")
		}
		if row := l.receipt(); l.reloads.Load() != 0 || row.Schedule.NextRunAt != 0 {
			t.Fatalf("shutdown: %d reloads, %+v", l.reloads.Load(), row.Schedule)
		}
	})
}

// Work admitted between the idle check and the reload must win.
func TestWorkAdmittedAfterIdleCheckDefersReload(t *testing.T) {
	m := New(nil)
	reloads := 0
	m.Configure(func() { reloads++ }, nil, func(context.Context) (bool, error) { return true, nil })
	m.RequestRecoveryReload()
	admitted, ready := m.readyToReload(t.Context())
	if !ready {
		t.Fatal("idle machine is not ready")
	}
	finish, err := m.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	finish()
	if m.reloadIfUnchanged(admitted) || reloads != 0 {
		t.Fatal("reloaded over work admitted after the idle check")
	}
	if !m.tryReload(t.Context()) || reloads != 1 {
		t.Fatal("deferred reload did not run")
	}
}
