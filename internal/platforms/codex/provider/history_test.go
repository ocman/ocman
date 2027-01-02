package codexprovider

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	codexappserver "github.com/ocman/ocman/internal/platforms/codex/appserver"
	"github.com/ocman/ocman/internal/rawhistory"
)

type fakeHistory struct {
	lists    map[bool][]codexappserver.Thread
	listErr  error
	threads  []*codexappserver.Thread // successive thread/read results
	reads    int
	readErr  error
	turns    []codexappserver.Turn
	turnsErr error
	items    []codexappserver.ItemEntry
	itemsErr error
	onTurns  func()
}

func (f *fakeHistory) ListThreads(_ context.Context, p codexappserver.ThreadListParams) ([]codexappserver.Thread, error) {
	if len(p.SourceKinds) == 0 || p.Archived == nil {
		return nil, errors.New("inventory must ask for every source and archive state")
	}
	return f.lists[*p.Archived], f.listErr
}

func (*fakeHistory) ListThreadsPage(context.Context, codexappserver.ThreadListParams) ([]codexappserver.Thread, string, error) {
	return nil, "", errors.New("unexpected recent listing")
}

func (f *fakeHistory) ReadThread(_ context.Context, _ string, turns bool) (*codexappserver.Thread, error) {
	if turns {
		return nil, errors.New("full-history reads are deprecated")
	}
	if f.readErr != nil {
		return nil, f.readErr
	}
	t := f.threads[min(f.reads, len(f.threads)-1)]
	f.reads++
	return t, nil
}

func (f *fakeHistory) ListTurns(_ context.Context, _, view string) ([]codexappserver.Turn, error) {
	if view != "notLoaded" {
		return nil, errors.New("turn items are read separately")
	}
	if f.onTurns != nil {
		f.onTurns()
	}
	return f.turns, f.turnsErr
}

func (f *fakeHistory) ListItems(context.Context, string) ([]codexappserver.ItemEntry, error) {
	return f.items, f.itemsErr
}

func recorded(t *testing.T) *fakeHistory {
	t.Helper()
	const dir = "testdata/0.164.0/"
	thread := load[codexappserver.ThreadReadResponse](t, dir+"thread-read.json").Thread
	return &fakeHistory{threads: []*codexappserver.Thread{&thread},
		turns: load[struct{ Data []codexappserver.Turn }](t, dir+"turns.json").Data,
		items: load[struct{ Data []codexappserver.ItemEntry }](t, dir+"items.json").Data}
}

var notLoaded = &codexappserver.RPCError{Code: -32600, Message: "thread not loaded: x"}

func TestRawHistoryReplaysWithoutAppServer(t *testing.T) {
	f := recorded(t)
	f.threads[0].UpdatedAt = time.Now().Unix()
	snapshot, err := (&HistoryReader{Client: f}).Snapshot(rawhistory.WithCapture(t.Context()), f.threads[0].ID)
	if err != nil || snapshot.RawReplay == nil {
		t.Fatalf("missing raw thread data: %v", err)
	}
	replayed, err := ReplayHistory(*snapshot.RawReplay)
	if err != nil || !reflect.DeepEqual(snapshot.Messages, replayed.Messages) || !reflect.DeepEqual(snapshot.Parts, replayed.Parts) {
		t.Fatalf("replay did not match the original conversation: %v", err)
	}
}

func TestSnapshotChangedDuringRead(t *testing.T) {
	f := recorded(t)
	later := *f.threads[0]
	later.UpdatedAt++
	f.threads = append(f.threads, &later)
	if _, err := (&HistoryReader{Client: f}).Snapshot(context.Background(), later.ID); !errors.Is(err, db.ErrHistoryChanged) {
		t.Fatalf("err = %v", err)
	}
}

func TestSnapshotErrors(t *testing.T) {
	other := errors.New("transport")
	cases := []struct {
		name string
		edit func(*fakeHistory)
		want error
	}{
		{"missing thread", func(f *fakeHistory) { f.readErr = notLoaded }, platforms.ErrNotFound},
		{"invalid id", func(f *fakeHistory) {
			f.readErr = &codexappserver.RPCError{Code: -32600, Message: "invalid thread id: bad"}
		}, platforms.ErrNotFound},
		{"other invalid request", func(f *fakeHistory) {
			f.readErr = &codexappserver.RPCError{Code: -32600, Message: "server shutting down"}
		}, nil},
		{"read failure", func(f *fakeHistory) { f.readErr = other }, other},
		{"turns vanish", func(f *fakeHistory) { f.turnsErr = notLoaded }, platforms.ErrNotFound},
		{"items fail", func(f *fakeHistory) { f.itemsErr = other }, other},
	}
	for _, tc := range cases {
		f := recorded(t)
		tc.edit(f)
		_, err := (&HistoryReader{Client: f}).Snapshot(context.Background(), "x")
		if err == nil || (tc.want != nil && !errors.Is(err, tc.want)) || (tc.want == nil && errors.Is(err, platforms.ErrNotFound)) {
			t.Errorf("%s: err = %v", tc.name, err)
		}
	}
	f := recorded(t)
	f.readErr = notLoaded
	if _, err := (&HistoryReader{Client: f}).SessionIdentityMetadata(context.Background(), "x"); !errors.Is(err, platforms.ErrNotFound) {
		t.Errorf("metadata err = %v", err)
	}
	// The second read failing after a good first read is still an error.
	f = recorded(t)
	f.threads = []*codexappserver.Thread{f.threads[0]}
	reader := &HistoryReader{Client: &failSecondRead{fakeHistory: f}}
	if _, err := reader.Snapshot(context.Background(), "x"); !errors.Is(err, platforms.ErrNotFound) {
		t.Errorf("second read err = %v", err)
	}
}

type failSecondRead struct{ *fakeHistory }

func (f *failSecondRead) ReadThread(ctx context.Context, id string, turns bool) (*codexappserver.Thread, error) {
	if f.reads > 0 {
		return nil, notLoaded
	}
	return f.fakeHistory.ReadThread(ctx, id, turns)
}

func TestThreadVersionFollowsRollout(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	if err := os.WriteFile(path, []byte("a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	th := &codexappserver.Thread{UpdatedAt: 7, Path: path}
	v1 := threadVersion(th)
	if !strings.HasPrefix(v1, "7:2:") {
		t.Fatalf("version = %q", v1)
	}
	// A write within the same second still changes the version.
	if err := os.WriteFile(path, []byte("a\nb\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, time.Now(), time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if threadVersion(th) == v1 {
		t.Fatal("version did not change with the rollout")
	}
	th.Path = filepath.Join(t.TempDir(), "gone.jsonl")
	if v := threadVersion(th); v != "7" {
		t.Fatalf("missing rollout version = %q", v)
	}
}

func TestSessionAndTitle(t *testing.T) {
	th := &codexappserver.Thread{ID: "t", ParentThreadID: "p", Preview: "  first line\nsecond", Cwd: "/r",
		CreatedAt: 1, UpdatedAt: 2, GitInfo: &codexappserver.GitInfo{Branch: "main"}}
	s := Session(th)
	if s.ParentID != "p" || s.Title != "first line" || s.Branch != "main" || s.TimeUpdated != 2000 {
		t.Fatalf("session = %+v", s)
	}
	th.Preview = strings.Repeat("é", 100)
	if r := []rune(Title(th)); len(r) != 80 || r[79] != '…' {
		t.Fatalf("long title = %q", Title(th))
	}
	if inferStatus(nil) != db.InferStoredSessionStatus("", "", "") {
		t.Fatal("empty thread status")
	}
}
