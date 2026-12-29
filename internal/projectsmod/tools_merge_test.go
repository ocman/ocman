package projectsmod

import (
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/state"
)

func TestProjectsToolFoldsMergedProjects(t *testing.T) {
	f := newLookupFixture(t, []db.ProjectStats{
		{Directory: "/data/old", LastUsed: 3 * day},
		{Directory: "/src/new", UpstreamKeys: []string{"forge/team/new"}, LastUsed: day},
		{Directory: "/src/clone", UpstreamKeys: []string{"forge/team/new"}, LastUsed: 2 * day},
	}, []db.ProjectStats{{Directory: "/home/old", RemoteID: "box"}})
	if err := f.store.MergeProjects(t.Context(),
		[]string{state.ProjectMergeKey("", "/data/old"), state.ProjectMergeKey("box", "/home/old")},
		state.ProjectMergeTarget{Key: state.ProjectMergeKey("", "/src/new"), Directory: "/src/new"}); err != nil {
		t.Fatal(err)
	}
	// Only the merged directory goes. Another clone was never merged away, and
	// a directory on another machine has no counterpart there to replace it.
	got := f.lookup(t, map[string]any{})
	if locations(got.Projects) != "local:/src/new local:/src/clone box:/home/old" || got.Total != 3 {
		t.Fatalf("list = %+v", got)
	}
	if row := got.Projects[0]; row.Name != "new" || row.LastActivity != "1970-01-04T00:00:00Z" {
		t.Fatalf("merged row = %+v", row)
	}
	if got := f.lookup(t, map[string]any{"query": "data/old"}); locations(got.Projects) != "local:/src/new" {
		t.Fatalf("the old name must find the merged project: %+v", got.Projects)
	}
}
