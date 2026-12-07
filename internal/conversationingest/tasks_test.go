package conversationingest

import (
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/state/statetest"
	"github.com/ocman/ocman/internal/tasksvc"
)

func taskManager(t *testing.T, m *Module) *tasksvc.Manager {
	t.Helper()
	d := statetest.Open(t, tasksvc.Schema)
	manager := tasksvc.New(d, 2)
	if err := manager.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(manager.Stop)
	m.deps.Tasks = manager
	return manager
}

func listTasks(t *testing.T, manager *tasksvc.Manager, status tasksvc.Status, kind string) []tasksvc.Task {
	t.Helper()
	tasks, err := manager.List(t.Context(), status, kind, 200)
	if err != nil {
		t.Fatal(err)
	}
	return tasks
}

// addSession lists a session in the fake source with the given content.
func addSession(f *fakeHistory, id, version, text string) {
	snapshot := historySnapshot(text)
	snapshot.Session.ID, snapshot.Version = id, version
	snapshot.Messages[0].SessionID, snapshot.Parts[0].SessionID = id, id
	for i := range f.entries {
		if f.entries[i].ID == id {
			f.entries[i].Version = version
			f.snapshots[id] = snapshot
			return
		}
	}
	f.entries = append(f.entries, db.HistoryEntry{ID: id, Version: version})
	f.snapshots[id] = snapshot
}

func TestVerificationReportsDrift(t *testing.T) {
	f := fakeSource("first")
	addSession(f, "other", "v1", "other")
	addSession(f, "changed", "v1", "changed")
	m, _ := testImporter(t, f)
	manager := taskManager(t, m)
	w := m.workers[0]
	if err := w.runPass(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	// Same hint, different content: a change normal passes cannot see.
	addSession(f, "session", "v1", "drifted")
	// A new hint read during verification is a normal change, not drift.
	addSession(f, "changed", "v2", "changed again")
	// A session the worker never stored.
	addSession(f, "new", "v1", "new")
	w.verifiedAt = time.Time{}
	if err := w.runPass(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	tasks := listTasks(t, manager, tasksvc.Succeeded, verifyTaskKind)
	if len(tasks) != 1 {
		t.Fatalf("verification task: %+v", tasks)
	}
	got := tasks[0].Progress.Counters
	if got["drifted"] != 1 || got["matched"] != 1 || got["changed"] != 1 || got["missing"] != 1 || tasks[0].Progress.Completed != 4 {
		t.Fatalf("verification counters: %+v", got)
	}
}
