package claudeprovider

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeOwnership(t testing.TB, path string, sessions map[string]owned) {
	t.Helper()
	data, err := json.Marshal(sessions)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func manyOwned(n int) map[string]owned {
	sessions := make(map[string]owned, n)
	for i := range n {
		dir := fmt.Sprintf("/Users/someone/src/github.com/example/.worktrees/project/session-%08d", i)
		sessions[fmt.Sprintf("00000000-0000-4000-8000-%012d", i)] = owned{
			Directory: dir, ProjectRoot: "/Users/someone/src/github.com/example/project",
			Title: "A session title of ordinary length", Created: int64(i), Started: true,
			Config: "/Users/someone/.claude",
		}
	}
	return sessions
}

// The sidebar looks up every live session twice a second, so a lookup in an
// unchanged file must not decode, or even copy, the whole ownership map.
func TestOwnedLookupDoesNotDecodeUnchangedOwnership(t *testing.T) {
	path := filepath.Join(t.TempDir(), "claude-sessions.json")
	writeOwnership(t, path, manyOwned(500))
	id := "00000000-0000-4000-8000-000000000042"
	OwnedProjectRoot(path, id)
	allocs := testing.AllocsPerRun(20, func() {
		if root, ok := OwnedProjectRoot(path, id); !ok || root != "/Users/someone/src/github.com/example/project" {
			t.Fatalf("OwnedProjectRoot = %q %v", root, ok)
		}
	})
	if allocs > 50 {
		t.Fatalf("lookup in unchanged ownership made %v allocations", allocs)
	}
}

// Same inode, size and mtime: only the content tells the writes apart.
func TestOwnedLookupSeesRewriteWithUnchangedMetadata(t *testing.T) {
	path := filepath.Join(t.TempDir(), "claude-sessions.json")
	stamp := time.Unix(1_700_000_000, 0)
	for _, root := range []string{"/aaa", "/bbb", "/aaa"} {
		writeOwnership(t, path, map[string]owned{"s": {ProjectRoot: root}})
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
		if got, ok := OwnedProjectRoot(path, "s"); !ok || got != root {
			t.Fatalf("OwnedProjectRoot = %q %v, want %q", got, ok, root)
		}
	}
}

func TestOwnedLookupFollowsGrowthShrinkAndLoss(t *testing.T) {
	path := filepath.Join(t.TempDir(), "claude-sessions.json")
	writeOwnership(t, path, map[string]owned{"a": {ProjectRoot: "/a"}})
	if _, ok := OwnedProjectRoot(path, "b"); ok {
		t.Fatal("unknown session is owned")
	}
	writeOwnership(t, path, map[string]owned{"a": {ProjectRoot: "/a"}, "b": {ProjectRoot: "/b"}})
	if root, ok := OwnedProjectRoot(path, "b"); !ok || root != "/b" {
		t.Fatalf("added session = %q %v", root, ok)
	}
	writeOwnership(t, path, map[string]owned{"b": {ProjectRoot: "/b"}})
	if _, ok := OwnedProjectRoot(path, "a"); ok {
		t.Fatal("removed session is still owned")
	}
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := OwnedProjectRoot(path, "b"); ok {
		t.Fatal("unreadable ownership answered from an earlier snapshot")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, ok := OwnedProjectRoot(path, "b"); ok {
		t.Fatal("missing ownership answered from an earlier snapshot")
	}
}

func TestForgetOwnershipReleasesSnapshot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "claude-sessions.json")
	writeOwnership(t, path, map[string]owned{"s": {ProjectRoot: "/a"}})
	OwnedProjectRoot(path, "s")
	if _, held := ownedSnapshots.Load(path); !held {
		t.Fatal("lookup kept no snapshot")
	}
	ForgetOwnership(path)
	if _, held := ownedSnapshots.Load(path); held {
		t.Fatal("snapshot outlived its connection")
	}
	if root, ok := OwnedProjectRoot(path, "s"); !ok || root != "/a" {
		t.Fatalf("lookup after release = %q %v", root, ok)
	}
}

func BenchmarkOwnedProjectRoot(b *testing.B) {
	path := filepath.Join(b.TempDir(), "claude-sessions.json")
	writeOwnership(b, path, manyOwned(1365))
	b.ReportAllocs()
	for b.Loop() {
		if _, ok := OwnedProjectRoot(path, "00000000-0000-4000-8000-000000000042"); !ok {
			b.Fatal("not owned")
		}
	}
}
