package conversationingest

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"

	"github.com/ocman/ocman/internal/statev2"
)

func captureLogs(t *testing.T) *logtest.Hook {
	t.Helper()
	logger := log.StandardLogger()
	previousHooks := logger.ReplaceHooks(make(log.LevelHooks))
	previousLevel := logger.GetLevel()
	t.Cleanup(func() {
		logger.ReplaceHooks(previousHooks)
		logger.SetLevel(previousLevel)
	})
	logger.SetLevel(log.DebugLevel)
	return logtest.NewGlobal()
}

// checkLevels consumes the log and checks how many lines each level has.
func checkLevels(t *testing.T, hook *logtest.Hook, debug, info, warn int) map[log.Level][]*log.Entry {
	t.Helper()
	got := map[log.Level][]*log.Entry{}
	for _, entry := range hook.AllEntries() {
		got[entry.Level] = append(got[entry.Level], entry)
	}
	hook.Reset()
	if len(got[log.DebugLevel]) != debug || len(got[log.InfoLevel]) != info || len(got[log.WarnLevel]) != warn {
		t.Fatalf("logged %d debug, %d info, %d warning, want %d, %d, %d: %+v", len(got[log.DebugLevel]),
			len(got[log.InfoLevel]), len(got[log.WarnLevel]), debug, info, warn, got)
	}
	return got
}

func verify(t *testing.T, w *sourceWorker) {
	t.Helper()
	w.verifiedAt = time.Time{}
	repair(t, w, nil)
}

// restart loads a new worker from the store, with its verification due.
func restart(t *testing.T, m *Module) *sourceWorker {
	t.Helper()
	w := NewModule(m.deps).workers[0]
	if err := w.ensureInstance(t.Context()); err != nil {
		t.Fatal(err)
	}
	w.verifiedAt = time.Time{}
	return w
}

func driftSource(t *testing.T) (*fakeHistory, *Module, *logtest.Hook) {
	t.Helper()
	f := fakeSource("first")
	addSession(f, "other", "v1", "other")
	m, _ := testImporter(t, f)
	m.workers[0].source.Label = "Codex"
	m.deps.Sources[0].Label = "Codex"
	repair(t, m.workers[0], nil)
	return f, m, captureLogs(t)
}

func TestDriftLogLevels(t *testing.T) {
	f, m, hook := driftSource(t)
	w := m.workers[0]

	verify(t, w)
	checkLevels(t, hook, 0, 0, 0)

	addSession(f, "session", "v1", "one")
	verify(t, w)
	got := checkLevels(t, hook, 1, 1, 0)
	if want := (log.Fields{"instance_id": w.instance.ID, "session_id": "session", "version": "v1"}); !reflect.DeepEqual(got[log.DebugLevel][0].Data, want) {
		t.Fatalf("debug fields: %+v", got[log.DebugLevel][0].Data)
	}
	if want := (log.Fields{"platform": "first", "source": "Codex", "instance_id": w.instance.ID, "drifted": 1, "matched": 1,
		"example_session_ids": []string{"session"}}); !reflect.DeepEqual(got[log.InfoLevel][0].Data, want) {
		t.Fatalf("summary fields: %+v", got[log.InfoLevel][0].Data)
	}

	// Only the repeated session belongs in the warning.
	addSession(f, "session", "v1", "two")
	addSession(f, "other", "v1", "first drift")
	verify(t, w)
	got = checkLevels(t, hook, 2, 1, 1)
	if want := (log.Fields{"platform": "first", "source": "Codex", "instance_id": w.instance.ID, "repeated": 1,
		"example_session_ids": []string{"session"}}); !reflect.DeepEqual(got[log.WarnLevel][0].Data, want) {
		t.Fatalf("warning fields: %+v", got[log.WarnLevel][0].Data)
	}
	if entry := w.drift.previous["session"]; entry != (driftEntry{Version: "v1", Passes: 2}) {
		t.Fatalf("consecutive passes: %+v", entry)
	}

	// A matching pass clears the record, so later drift is new again.
	verify(t, w)
	checkLevels(t, hook, 0, 0, 0)
	addSession(f, "session", "v1", "three")
	verify(t, w)
	checkLevels(t, hook, 1, 1, 0)
}

func TestDriftWithChangedVersionIsNotRepeated(t *testing.T) {
	f, m, hook := driftSource(t)
	w := m.workers[0]
	addSession(f, "session", "v1", "one")
	verify(t, w)
	checkLevels(t, hook, 1, 1, 0)
	addSession(f, "session", "v2", "ordinary update")
	repair(t, w, nil)
	checkLevels(t, hook, 0, 0, 0)
	addSession(f, "session", "v2", "two")
	verify(t, w)
	checkLevels(t, hook, 1, 1, 0)
}

func TestDriftRecordSurvivesRestart(t *testing.T) {
	for _, tt := range []struct {
		name, stored string
		warnings     int
	}{
		{"kept", "", 1},
		{"corrupt", `{"session":{"version":"v1","passes":1},"other":7}`, 0},
		{"missing", "-", 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f, m, hook := driftSource(t)
			w := m.workers[0]
			addSession(f, "session", "v1", "one")
			verify(t, w)
			checkLevels(t, hook, 1, 1, 0)
			if tt.stored != "" {
				value := tt.stored
				if value == "-" {
					value = ""
				}
				if err := m.deps.Store.SetSourceState(t.Context(), w.instance.ID, verifyDriftKey, value); err != nil {
					t.Fatal(err)
				}
			}
			addSession(f, "session", "v1", "two")
			repair(t, restart(t, m), nil)
			checkLevels(t, hook, 1, 1, tt.warnings)
		})
	}
}

// Drift repaired before an interruption matches when it is read again, so it
// must be remembered, also when a restart rereads every session.
func TestDriftSurvivesInterruptedPass(t *testing.T) {
	for _, restarted := range []bool{false, true} {
		t.Run(fmt.Sprintf("restart=%v", restarted), func(t *testing.T) {
			f, m, hook := driftSource(t)
			w := m.workers[0]
			addSession(f, "session", "v1", "one")
			verify(t, w)
			checkLevels(t, hook, 1, 1, 0)

			addSession(f, "session", "v1", "two")
			w.verifiedAt = time.Time{}
			p, err := w.prepare(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			before := f.reads
			f.afterSnapshot = func() {
				if f.reads == before+2 {
					cancel() // "session" is repaired; "other" did not finish
				}
			}
			if err := w.execute(ctx, p, nil); err == nil {
				t.Fatal("interrupted verification succeeded")
			}
			f.afterSnapshot = nil
			checkLevels(t, hook, 1, 0, 0)

			if restarted {
				w = restart(t, m)
			}
			repair(t, w, nil)
			got := checkLevels(t, hook, 0, 1, 1)
			if data := got[log.InfoLevel][0].Data; data["drifted"] != 1 || data["matched"] != 1 {
				t.Fatalf("summary does not cover the whole pass: %+v", data)
			}
			// The finished pass leaves nothing behind for the next one.
			w = restart(t, m)
			repair(t, w, nil)
			checkLevels(t, hook, 0, 0, 0)
		})
	}
}

func TestDriftReportWaitsForFailedAndDeferredSessions(t *testing.T) {
	for _, tt := range []struct {
		name       string
		fail, heal func(*fakeHistory)
	}{
		{"failed", func(f *fakeHistory) { delete(f.snapshots, "other") }, func(f *fakeHistory) { addSession(f, "other", "v1", "other") }},
		{"deferred", func(f *fakeHistory) {
			f.afterSnapshot = func() { f.changingReads = snapshotAttempts } // every read after "session"
		}, func(f *fakeHistory) { f.afterSnapshot, f.changingReads = nil, 0 }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f, m, hook := driftSource(t)
			w := m.workers[0]
			addSession(f, "session", "v1", "one")
			verify(t, w)
			checkLevels(t, hook, 1, 1, 0)

			addSession(f, "session", "v1", "two")
			tt.fail(f)
			w.verifiedAt = time.Time{}
			for attempt := range 2 {
				if err := w.repair(t.Context(), nil); err == nil {
					t.Fatal("incomplete verification succeeded")
				}
				checkLevels(t, hook, 1-attempt, 0, 0)
			}
			tt.heal(f)
			repair(t, w, nil)
			checkLevels(t, hook, 0, 1, 1)
		})
	}
}

// A completion that cannot be stored is retried, and must not compare the
// pass with itself.
func TestDriftCompletionRetriesAfterFailedWrite(t *testing.T) {
	f, m, hook := driftSource(t)
	w := m.workers[0]
	addSession(f, "session", "v1", "one")
	w.drift.noteDrift("session", "v1")
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := w.completeVerification(cancelled); err == nil {
		t.Fatal("unsaved completion succeeded")
	}
	checkLevels(t, hook, 0, 0, 0)
	if err := w.completeVerification(t.Context()); err != nil {
		t.Fatal(err)
	}
	checkLevels(t, hook, 0, 1, 0)
}

func TestDriftExamplesAreLimited(t *testing.T) {
	_, m, hook := driftSource(t)
	w := m.workers[0]
	for i := range driftExamples + 2 {
		w.drift.noteDrift(fmt.Sprintf("s%d", i), "v1")
	}
	if err := w.completeVerification(t.Context()); err != nil {
		t.Fatal(err)
	}
	got := checkLevels(t, hook, 0, 1, 0)
	if ids := got[log.InfoLevel][0].Data["example_session_ids"]; !reflect.DeepEqual(ids, []string{"s0", "s1", "s2", "s3", "s4"}) {
		t.Fatalf("examples: %v", ids)
	}
}

// A killed process never unwinds, so the repair itself must record the drift.
func TestDriftSurvivesCrashAfterRepair(t *testing.T) {
	f, m, hook := driftSource(t)
	w := m.workers[0]
	addSession(f, "session", "v1", "one")
	verify(t, w)
	checkLevels(t, hook, 1, 1, 0)

	addSession(f, "session", "v1", "two")
	before := f.reads
	var reloaded *sourceWorker
	f.afterSnapshot = func() {
		if f.reads == before+2 { // "session" is committed; "other" is being read
			reloaded = restart(t, m)
		}
	}
	w.verifiedAt = time.Time{}
	p, err := w.prepare(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.execute(t.Context(), p, nil); err != nil {
		t.Fatal(err)
	}
	f.afterSnapshot = nil
	hook.Reset() // the crashed worker would not have logged its completion
	repair(t, reloaded, nil)
	checkLevels(t, hook, 0, 1, 1)
}

// The record and the verification time must change together: a restart between
// them would verify again without the drift the record already consumed.
func TestDriftCompletionIsAtomic(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state_conv.db")
	store, err := statev2.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { raw.Close() })
	f := fakeSource("first")
	m := NewModule(Deps{Store: store, OwnerID: "owner", ReadTimeout: time.Second, Sources: []Source{{AdapterID: f.key, Reader: f}}})
	if err := m.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	w := m.workers[0]
	repair(t, w, nil)
	hook := captureLogs(t)
	addSession(f, "session", "v1", "one")
	verify(t, w)
	checkLevels(t, hook, 1, 1, 0)

	addSession(f, "session", "v1", "two")
	if _, err := raw.ExecContext(t.Context(), `CREATE TRIGGER fail_verified BEFORE INSERT ON source_state
		WHEN NEW.key='verified-at' BEGIN SELECT RAISE(ABORT,'interrupted'); END`); err != nil {
		t.Fatal(err)
	}
	w.verifiedAt = time.Time{}
	if err := w.repair(t.Context(), nil); err == nil {
		t.Fatal("completion without a verification time succeeded")
	}
	checkLevels(t, hook, 1, 0, 0)
	// Once more without execute unwinding, as when the process dies here.
	if err := w.completeVerification(t.Context()); err == nil {
		t.Fatal("completion without a verification time succeeded")
	}
	if _, err := raw.ExecContext(t.Context(), `DROP TRIGGER fail_verified`); err != nil {
		t.Fatal(err)
	}
	repair(t, restart(t, m), nil)
	checkLevels(t, hook, 0, 1, 1)
}
