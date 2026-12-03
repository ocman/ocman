package git

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFactoryDiffRedFlags(t *testing.T) {
	ctx := t.Context()
	repo := initTestRepo(t)
	gitRun(t, repo, "branch", "-M", "main")
	write := func(dir, name, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(repo, "pkg/a_test.go", "package pkg\n")
	write(repo, "pkg/b_test.go", "package pkg\n")
	gitRun(t, repo, "add", ".")
	gitRun(t, repo, "commit", "-m", "tests")
	created, err := CreateWorktree(ctx, CreateWorktreeRequest{RepoRoot: repo, Branch: "factory/flags", NewBranch: true, BaseRef: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if path, err := FactoryWorktreePath(ctx, repo, "factory/flags"); err != nil || filepath.Clean(path) != filepath.Clean(created.Path) {
		t.Fatalf("worktree path = %q, %v", path, err)
	}
	if _, err := FactoryWorktreePath(ctx, repo, "factory/missing"); err == nil {
		t.Fatal("missing branch worktree was found")
	}
	if flags, partial, err := FactoryDiffRedFlags(ctx, created.Path, "main"); err != nil || partial || len(flags) != 0 {
		t.Fatalf("clean branch flags = %v, %v", flags, err)
	}
	gitRun(t, created.Path, "rm", "-q", "pkg/a_test.go")
	write(created.Path, "pkg/b_test.go", "package pkg\n\nfunc TestB(t *testing.T) { t.Skip(\"later\") }\n")
	write(created.Path, "web/app.ts", "// eslint-disable-next-line\nexport const x = 1\n")
	write(created.Path, "Makefile", "test:\n\ttrue\n")
	gitRun(t, created.Path, "add", "-A")
	gitRun(t, created.Path, "commit", "-m", "cheat")
	flags, partial, err := FactoryDiffRedFlags(ctx, created.Path, "main")
	if err != nil || partial {
		t.Fatalf("flags = %v, partial = %v, err = %v", flags, partial, err)
	}
	got := strings.Join(flags, "\n")
	for _, want := range []string{"deleted test file pkg/a_test.go", "pkg/b_test.go adds", "t.Skip", "web/app.ts adds", "eslint-disable", "changed check configuration Makefile"} {
		if !strings.Contains(got, want) {
			t.Errorf("flags missing %q:\n%s", want, got)
		}
	}
	if _, _, err := FactoryDiffRedFlags(ctx, created.Path, "no-such-target"); err == nil {
		t.Fatal("unknown target was accepted")
	}
}

func TestFactoryDiffRedFlagsPrefersRemoteTrackingTarget(t *testing.T) {
	ctx := t.Context()
	repo := initTestRepo(t)
	gitRun(t, repo, "branch", "-M", "main")
	remote := filepath.Join(t.TempDir(), "remote.git")
	gitRun(t, repo, "init", "--bare", remote)
	gitRun(t, repo, "remote", "add", "origin", remote)
	gitRun(t, repo, "push", "-u", "origin", "main")
	created, err := CreateWorktree(ctx, CreateWorktreeRequest{RepoRoot: repo, Branch: "factory/base", NewBranch: true, BaseRef: "main"})
	if err != nil {
		t.Fatal(err)
	}
	// A stale local main that gained an unrelated test deletion must not
	// be attributed to the Factory branch.
	if err := os.WriteFile(filepath.Join(repo, "x_test.go"), []byte("package x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitRun(t, repo, "add", ".")
	gitRun(t, repo, "commit", "-m", "local only")
	gitRun(t, repo, "rm", "-q", "x_test.go")
	gitRun(t, repo, "commit", "-m", "local only delete")
	if head, dirty, err := FactoryWorktreeState(ctx, created.Path); err != nil || dirty || head == "" {
		t.Fatalf("state = %q %v %v", head, dirty, err)
	}
	flags, partial, err := FactoryDiffRedFlags(ctx, created.Path, "main")
	if err != nil || partial || len(flags) != 0 {
		t.Fatalf("flags = %v, partial = %v, err = %v", flags, partial, err)
	}
}

// TestFactoryDiffRedFlagsQuotedPaths pins that flags name files git
// C-quotes (non-ASCII bytes) or decorates (a TAB after a path with a
// space) by their real path.
func TestFactoryDiffRedFlagsQuotedPaths(t *testing.T) {
	ctx := t.Context()
	repo := initTestRepo(t)
	gitRun(t, repo, "config", "core.quotePath", "true")
	gitRun(t, repo, "branch", "-M", "main")
	if err := os.MkdirAll(filepath.Join(repo, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "pkg", "é_test.go"), []byte("package pkg\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitRun(t, repo, "add", ".")
	gitRun(t, repo, "commit", "-m", "tests")
	created, err := CreateWorktree(ctx, CreateWorktreeRequest{RepoRoot: repo, Branch: "factory/quoted", NewBranch: true, BaseRef: "main"})
	if err != nil {
		t.Fatal(err)
	}
	gitRun(t, created.Path, "rm", "-q", "pkg/é_test.go")
	if err := os.MkdirAll(filepath.Join(created.Path, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"pkg/ü_test.go", "pkg/with space_test.go"} {
		if err := os.WriteFile(filepath.Join(created.Path, name), []byte("package pkg\n// nolint\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	gitRun(t, created.Path, "add", "-A")
	gitRun(t, created.Path, "commit", "-m", "quoted")
	flags, partial, err := FactoryDiffRedFlags(ctx, created.Path, "main")
	if err != nil || partial {
		t.Fatalf("flags = %v, partial = %v, err = %v", flags, partial, err)
	}
	want := []string{"deleted test file pkg/é_test.go", `pkg/with space_test.go adds "// nolint"`, `pkg/ü_test.go adds "// nolint"`}
	if strings.Join(flags, "\n") != strings.Join(want, "\n") {
		t.Fatalf("flags = %q, want %q", flags, want)
	}
}

// TestFactoryDiffRedFlagsHeaderLookalikeContent pins that an added line
// beginning with "++" (diff line "+++ …") is hunk content: it neither
// renames the file later flags are attributed to nor hides a suppression
// marker on that line.
func TestFactoryDiffRedFlagsHeaderLookalikeContent(t *testing.T) {
	ctx := t.Context()
	repo := initTestRepo(t)
	gitRun(t, repo, "branch", "-M", "main")
	created, err := CreateWorktree(ctx, CreateWorktreeRequest{RepoRoot: repo, Branch: "factory/lookalike", NewBranch: true, BaseRef: "main"})
	if err != nil {
		t.Fatal(err)
	}
	body := "package pkg\n++ b/evil\n++ t.Skip()\nfunc TestC(t *testing.T) { t.Skip() }\n"
	if err := os.MkdirAll(filepath.Join(created.Path, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(created.Path, "pkg", "c_test.go"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	gitRun(t, created.Path, "add", "-A")
	gitRun(t, created.Path, "commit", "-m", "lookalike")
	flags, partial, err := FactoryDiffRedFlags(ctx, created.Path, "main")
	if err != nil || partial {
		t.Fatalf("flags = %v, partial = %v, err = %v", flags, partial, err)
	}
	want := []string{`pkg/c_test.go adds "++ t.Skip()"`, `pkg/c_test.go adds "func TestC(t *testing.T) { t.Skip() }"`}
	if strings.Join(flags, "\n") != strings.Join(want, "\n") {
		t.Fatalf("flags = %q, want %q", flags, want)
	}
}
