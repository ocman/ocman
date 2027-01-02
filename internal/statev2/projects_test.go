package statev2

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"
)

func TestStoredProjectsScopeTotalsAndDirectoryEvidence(t *testing.T) {
	d := openTestDB(t)
	register(t, d, "second")
	if err := d.RegisterInstance(t.Context(), Instance{ID: "foreign", OwnerID: "other", Platform: "test", SourceKey: "foreign"}); err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct {
		instance, id, dir, root string
		helper, deleted         bool
	}{
		{"first", "root", "/repo/worktree", "/repo", false, false},
		{"first", "helper", "/repo/worktree", "/repo", true, false},
		{"second", "root", "/repo/worktree", "/repo", false, false},
		{"foreign", "root", "/foreign", "/foreign", false, false},
		{"first", "deleted", "/deleted", "/deleted", false, true},
		{"first", "empty", "", "", false, false},
	} {
		commit(t, d, Batch{Session: Session{Key: Key{InstanceID: row.instance, SessionID: row.id}, Directory: row.dir, ProjectID: "project", Subagent: row.helper, SourceDeleted: row.deleted, UpdatedAt: 20, Extensions: json.RawMessage(`{"ProjectDirectory":"` + row.root + `"}`)}, Messages: []Message{{ID: "m", Role: "assistant", Extensions: json.RawMessage(`{"role":"assistant","tokens":{"input":7,"output":3},"cost":0.5}`)}}})
	}
	projects, err := d.Projects(t.Context(), "owner")
	if err != nil || len(projects) != 1 {
		t.Fatalf("%+v %v", projects, err)
	}
	if got := projects[0]; got.Directory != "/repo/worktree" || got.SessionCount != 2 || got.MessageCount != 3 || got.TotalTokensIn != 21 || got.TotalTokensOut != 9 || got.TotalCost != 1.5 || got.LastUsed != 20 {
		t.Fatal(got)
	}
	if dirs, err := d.Directories(t.Context(), "owner"); err != nil || !reflect.DeepEqual(dirs, []string{"/repo/worktree"}) {
		t.Fatalf("%v %v", dirs, err)
	}
	if root, err := d.ProjectDirectory(t.Context(), "owner", "project"); err != nil || root != "/repo" {
		t.Fatalf("%q %v", root, err)
	}
	commit(t, d, Batch{Session: Session{Key: Key{InstanceID: "second", SessionID: "ambiguous"}, ProjectID: "project", Extensions: json.RawMessage(`{"ProjectDirectory":"/elsewhere"}`)}})
	if _, err := d.ProjectDirectory(t.Context(), "owner", "project"); !errors.Is(err, ErrConflict) {
		t.Fatalf("ambiguous project accepted: %v", err)
	}
}

func TestDirectoriesOrdersByMostRecentSession(t *testing.T) {
	d := openTestDB(t)
	register(t, d, "first")
	for id, row := range map[string]struct {
		dir     string
		updated int64
	}{"a": {"/a", 20}, "b-old": {"/b", 10}, "b-new": {"/b", 30}, "c": {"/c", 20}} {
		commit(t, d, Batch{Session: Session{Key: Key{InstanceID: "first", SessionID: id}, Directory: row.dir, UpdatedAt: row.updated}})
	}
	if dirs, err := d.Directories(t.Context(), "owner"); err != nil || !reflect.DeepEqual(dirs, []string{"/b", "/a", "/c"}) {
		t.Fatalf("%v %v", dirs, err)
	}
}

func TestStoredProjectQueriesValidateScopeAndFailClosed(t *testing.T) {
	d := openTestDB(t)
	if version, err := d.ProjectVersion(t.Context(), "owner"); err != nil || version != 0 {
		t.Fatalf("empty version: %d %v", version, err)
	}
	if _, err := d.ProjectVersion(t.Context(), ""); err == nil {
		t.Fatal("empty version owner accepted")
	}
	if _, err := d.Projects(t.Context(), ""); err == nil {
		t.Fatal("empty owner accepted")
	}
	if _, err := d.Directories(t.Context(), ""); err == nil {
		t.Fatal("empty owner accepted")
	}
	if _, err := d.ProjectDirectory(t.Context(), "", "p"); err == nil {
		t.Fatal("empty owner accepted")
	}
	for _, project := range []string{"", "missing"} {
		if root, err := d.ProjectDirectory(t.Context(), "owner", project); err != nil || root != "" {
			t.Fatalf("%q %v", root, err)
		}
	}
	for n, ext := range []string{`{}`, `{"ProjectDirectory":"/"}`, `{"ProjectDirectory":1}`, `{"ProjectDirectory":[]}`} {
		commit(t, d, Batch{Session: Session{Key: Key{InstanceID: "first", SessionID: string(rune('a' + n))}, ProjectID: "unattributed", Extensions: json.RawMessage(ext)}})
	}
	if root, err := d.ProjectDirectory(t.Context(), "owner", "unattributed"); err != nil || root != "" {
		t.Fatalf("invalid evidence accepted: %q %v", root, err)
	}
	if version, err := d.ProjectVersion(t.Context(), "owner"); err != nil || version != 4 {
		t.Fatalf("committed version: %d %v", version, err)
	}
	if version, err := d.ProjectVersion(t.Context(), "other"); err != nil || version != 0 {
		t.Fatalf("owner leak: %d %v", version, err)
	}
	_ = d.Close()
	if _, err := d.ProjectVersion(t.Context(), "owner"); err == nil {
		t.Fatal("closed version DB accepted")
	}
	if _, err := d.Projects(t.Context(), "owner"); err == nil {
		t.Fatal("closed DB accepted")
	}
	if _, err := d.Directories(t.Context(), "owner"); err == nil {
		t.Fatal("closed DB accepted")
	}
	if _, err := d.ProjectDirectory(t.Context(), "owner", "p"); err == nil {
		t.Fatal("closed DB accepted")
	}
}

// factProjectsQuery counts every message fact and reads the subagent flag from
// the session itself. It is the reference for projectsQuery.
const factProjectsQuery = `SELECT a.directory,SUM(CASE WHEN s.is_subagent=0 THEN 1 ELSE 0 END),
	SUM((SELECT count(*) FROM analytics_fact f WHERE f.instance_id=a.instance_id AND f.session_id=a.id)),
	max(a.time_updated),sum(a.input_tokens),sum(a.output_tokens),sum(a.cost)
	FROM analytics_session a JOIN session s ON s.instance_id=a.instance_id AND s.id=a.id
	JOIN instance i ON i.id=a.instance_id
	WHERE i.owner_id=? AND a.source_deleted=0 AND a.directory!=''
	GROUP BY a.directory ORDER BY max(a.time_updated) DESC,a.directory`

// Projects reads summaries only, so every way to write history must keep them
// equal to the sessions and messages they summarize.
func TestProjectsMatchSessionsAndMessagesAfterEveryWrite(t *testing.T) {
	d := openTestDB(t)
	message := func(id, role string, hour int64) Message {
		return Message{ID: id, Role: role, CreatedAt: hour*3600000 + 1, ConversationVisible: true, Extensions: json.RawMessage(`{"role":"` + role + `","tokens":{"input":2,"output":1}}`)}
	}
	check := func(step string, sessions, messages int) {
		t.Helper()
		got, err := d.Projects(t.Context(), "owner")
		if err != nil || len(got) != 1 || got[0].SessionCount != sessions || got[0].MessageCount != messages {
			t.Fatalf("%s: %+v %v, want %d sessions and %d messages", step, got, err, sessions, messages)
		}
		want := ProjectSummary{}
		if err := d.db.QueryRow(factProjectsQuery, "owner").Scan(&want.Directory, &want.SessionCount, &want.MessageCount, &want.LastUsed, &want.TotalTokensIn, &want.TotalTokensOut, &want.TotalCost); err != nil || got[0] != want {
			t.Fatalf("%s: got %+v, want %+v (%v)", step, got[0], want, err)
		}
	}
	session := Session{Key: Key{InstanceID: "first", SessionID: "one"}, Directory: "/repo", UpdatedAt: 1, Extensions: json.RawMessage(`{}`)}
	revision := commit(t, d, Batch{Session: session, Complete: true, Messages: []Message{message("a", "user", 1), message("b", "assistant", 1), message("c", "tool", 2)}}).Revision
	check("snapshot", 1, 3)
	revision = commit(t, d, Batch{Session: session, ExpectedRevision: revision, Messages: []Message{message("d", "assistant", 2)}}).Revision
	check("partial commit", 1, 4)
	revision = commit(t, d, Batch{Session: session, ExpectedRevision: revision, Messages: []Message{message("d", "assistant", 9)}}).Revision
	check("message moved to another hour", 1, 4)
	commit(t, d, Batch{Session: session, ExpectedRevision: revision, Complete: true, Messages: []Message{message("a", "user", 1), message("b", "assistant", 1)}})
	stored, err := d.Projects(t.Context(), "owner")
	if err != nil {
		t.Fatal(err)
	}
	check("smaller snapshot", 1, stored[0].MessageCount)
	base := stored[0].MessageCount
	cursor := ""
	stream := func(b StreamBatch) {
		t.Helper()
		next := cursor + "x"
		if _, err := d.ApplyStream(t.Context(), StreamUpdate{InstanceID: "first", Checkpoint: CheckpointUpdate{Stream: "live", ExpectedCursor: cursor, Cursor: next}, Batches: []StreamBatch{b}}); err != nil {
			t.Fatal(err)
		}
		cursor = next
	}
	stream(StreamBatch{Key: session.Key, Messages: []Message{message("e", "assistant", 3)}})
	check("streamed message", 1, base+1)
	stream(StreamBatch{Key: session.Key, RemovedMessages: []string{"e"}})
	check("streamed removal", 1, base)
	helper := session
	helper.Subagent = true
	stream(StreamBatch{Session: &helper})
	check("session became a subagent", 0, base)
	if err := d.rekeySessions(t.Context(), "first", map[string]string{"one": "renamed"}); err != nil {
		t.Fatal(err)
	}
	check("rekeyed session", 0, base)
}

func TestChangedDirectories(t *testing.T) {
	d := openTestDB(t)
	if err := d.RegisterInstance(t.Context(), Instance{ID: "foreign", OwnerID: "other", Platform: "test", SourceKey: "foreign"}); err != nil {
		t.Fatal(err)
	}
	add := func(instance, id, dir string, deleted bool) {
		t.Helper()
		commit(t, d, Batch{Session: Session{Key: Key{InstanceID: instance, SessionID: id}, Directory: dir, SourceDeleted: deleted}})
	}
	add("first", "old", "/old", false)
	since, err := d.ProjectVersion(t.Context(), "owner")
	if err != nil {
		t.Fatal(err)
	}
	if dirs, err := d.ChangedDirectories(t.Context(), "owner", since); err != nil || len(dirs) != 0 {
		t.Fatalf("unchanged history listed %v %v", dirs, err)
	}
	add("first", "a", "/new", false)
	add("first", "b", "/new", false)
	add("first", "deleted", "/deleted", true)
	add("first", "none", "", false)
	add("foreign", "x", "/foreign", false)
	if dirs, err := d.ChangedDirectories(t.Context(), "owner", since); err != nil || !reflect.DeepEqual(dirs, []string{"/new"}) {
		t.Fatalf("changed directories = %v %v", dirs, err)
	}
	if _, err := d.ChangedDirectories(t.Context(), "", 0); err == nil {
		t.Fatal("empty owner accepted")
	}
	_ = d.Close()
	if _, err := d.ChangedDirectories(t.Context(), "owner", 0); err == nil {
		t.Fatal("closed DB accepted")
	}
}

func TestSessionMessageCountsAreBackfilledOnUpgrade(t *testing.T) {
	d := openTestDB(t)
	b := fixture("first")
	extra := b.Messages[0]
	extra.ID, extra.Position, extra.Role = "question", 1, "user"
	b.Messages = append(b.Messages, extra)
	commit(t, d, b)
	commit(t, d, Batch{Session: Session{Key: Key{InstanceID: "first", SessionID: "empty"}, Directory: "/empty"}})
	if _, err := d.db.Exec(dropSessionMessages + `PRAGMA user_version=` + fmt.Sprint(migrationIndex(t, sessionMessagesSchema))); err != nil {
		t.Fatal(err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	upgraded, err := Open(d.path)
	if err != nil {
		t.Fatal(err)
	}
	defer upgraded.Close()
	projects, err := upgraded.Projects(t.Context(), "owner")
	if err != nil || len(projects) != 2 || projects[0].MessageCount != 2 || projects[1].MessageCount != 0 {
		t.Fatalf("upgraded projects = %+v %v", projects, err)
	}
}
