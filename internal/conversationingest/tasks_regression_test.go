package conversationingest

import (
	"errors"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/tasksvc"
)

func TestVerificationRetriesRecordFailureOnceAndReportRecovery(t *testing.T) {
	f := bulkHistory(2)
	m, _ := testImporter(t, f)
	manager := taskManager(t, m)
	w := m.workers[0]
	if err := w.sweepChecked(t.Context()); err != nil {
		t.Fatal(err)
	}
	w.verifiedAt = time.Time{}
	second := f.snapshots["session-1"]
	delete(f.snapshots, "session-1")
	for range 3 {
		if err := w.sweepInventory(t.Context()); err == nil || !w.verifiedAt.IsZero() {
			t.Fatalf("failed verification looked complete: %v", err)
		}
	}
	if tasks := listTasks(t, manager, tasksvc.Failed, ""); len(tasks) != 1 || tasks[0].Kind != verifyTaskKind {
		t.Fatalf("identical retries should record one failed verification task, got %+v", tasks)
	}
	f.snapshots["session-1"] = second
	before := f.reads
	if err := w.sweepInventory(t.Context()); err != nil || w.verifiedAt.IsZero() {
		t.Fatalf("verification did not finish after recovery: %v", err)
	}
	if f.reads != before+1 {
		t.Fatalf("recovery read %d sessions, want 1", f.reads-before)
	}
	if tasks := listTasks(t, manager, tasksvc.Succeeded, verifyTaskKind); len(tasks) != 1 ||
		tasks[0].Progress.Completed != 1 || tasks[0].Progress.Counters["matched"] != 1 || tasks[0].Progress.Counters["skipped"] != 1 {
		t.Fatalf("recovery did not record its completed verification: %+v", tasks)
	}
}

func TestLiveSessionUpdateIsNotRecordedAsTask(t *testing.T) {
	f := fakeSource("first")
	m, _ := testImporter(t, f)
	manager := taskManager(t, m)
	w := m.workers[0]
	if err := w.runPass(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	// A session being written changes while the source keeps its hint moving.
	f.snapshots["session"] = historySnapshot("live update")
	f.snapshots["session"].Version = "v2"
	f.entries[0].Version = "v2"
	if err := w.runPass(t.Context(), map[string]bool{"session": true}); err != nil {
		t.Fatal(err)
	}
	if tasks := listTasks(t, manager, "", ""); len(tasks) != 1 {
		t.Fatalf("live single-session update recorded a task each poll: %d tasks", len(tasks))
	}
}

func TestRepeatedFailuresOfSeveralSessionsAreRecordedOnce(t *testing.T) {
	f := fakeSource("first")
	addSession(f, "other", "v1", "other")
	m, _ := testImporter(t, f)
	manager := taskManager(t, m)
	w := m.workers[0]
	if err := w.runPass(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	f.snapshotErr = errors.New("source read failed")
	f.entries[0].Version, f.entries[1].Version = "v2", "v2"
	for range 3 {
		if err := w.runPass(t.Context(), nil); err == nil {
			t.Fatal("failed reads looked successful")
		}
	}
	if tasks := listTasks(t, manager, tasksvc.Failed, syncTaskKind); len(tasks) != 1 {
		t.Fatalf("repeated multi-session failure recorded %d tasks, want 1", len(tasks))
	}
}

func TestActiveSessionIsDeferredNotFailed(t *testing.T) {
	f := fakeSource("first")
	m, store := testImporter(t, f)
	manager := taskManager(t, m)
	w := m.workers[0]
	if err := w.runPass(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	// A session written continuously fails every attempt within one pass.
	f.snapshots["session"] = historySnapshot("while writing")
	f.snapshots["session"].Version = "v2"
	f.entries[0].Version = "v2"
	f.changingReads = 100
	if err := w.runPass(t.Context(), nil); err != nil {
		t.Fatalf("an actively written session failed the pass: %v", err)
	}
	if tasks := listTasks(t, manager, tasksvc.Failed, syncTaskKind); len(tasks) != 0 {
		t.Fatalf("deferred session recorded as failure: %+v", tasks)
	}
	f.changingReads = 0
	if err := w.runPass(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if text, _ := importText(t, store, sourceKey("first")); text != "while writing" {
		t.Fatalf("deferred session not imported on the next poll: %q", text)
	}
}
