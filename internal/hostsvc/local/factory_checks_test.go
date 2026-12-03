package local

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/gitexec"
)

func factoryCheckRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "init"}, {"checkout", "-q", "-b", "factory/e1"}} {
		if out, err := gitexec.Command(t.Context(), append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return repo
}

func TestRunFactoryChecksReportsEveryCommand(t *testing.T) {
	repo := factoryCheckRepo(t)
	h := &Host{}
	passed, report, err := h.RunFactoryChecks(t.Context(), repo, "factory/e1", "main", []string{"echo hello; echo CI=$CI", "echo broken >&2; exit 3"})
	if err != nil {
		t.Fatal(err)
	}
	if passed {
		t.Fatal("a failing command reported a pass")
	}
	for _, want := range []string{"$ echo hello", "exit 0", "CI=1", "exit 3", "broken", "Test-integrity scan: no deleted tests"} {
		if !strings.Contains(report, want) {
			t.Errorf("report missing %q:\n%s", want, report)
		}
	}
	passed, _, err = h.RunFactoryChecks(t.Context(), repo, "factory/e1", "main", []string{"true"})
	if err != nil || !passed {
		t.Fatalf("passing checks = %v, %v", passed, err)
	}
	if _, _, err := h.RunFactoryChecks(t.Context(), repo, "factory/missing", "main", []string{"true"}); err == nil {
		t.Fatal("missing worktree was accepted")
	}
	_, report, _ = h.RunFactoryChecks(t.Context(), repo, "factory/e1", "no-such-target", []string{"true"})
	if !strings.Contains(report, "Test-integrity scan unavailable") {
		t.Fatalf("unknown target report:\n%s", report)
	}
}

func TestRunFactoryCheckTruncatesAndTimesOut(t *testing.T) {
	repo := factoryCheckRepo(t)
	_, report, err := (&Host{}).RunFactoryChecks(t.Context(), repo, "factory/e1", "main", []string{"head -c 9000 /dev/zero | tr '\\0' x"})
	if err != nil || !strings.Contains(report, "…") || strings.Count(report, "x") > factoryCheckOutputTail+10 {
		t.Fatalf("long output was not truncated (%d bytes), %v", len(report), err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	out, code := runFactoryCheck(ctx, repo, "sleep 30 & wait")
	if code != -1 || !strings.Contains(out, "timed out") || time.Since(start) > 10*time.Second {
		t.Fatalf("timeout = %d %q after %s", code, out, time.Since(start))
	}
	if out, code := runFactoryCheck(t.Context(), "/definitely/missing/dir", "true"); code != -1 || out == "" {
		t.Fatalf("start failure = %d %q", code, out)
	}
}

func TestRunFactoryChecksPinsACleanHead(t *testing.T) {
	repo := factoryCheckRepo(t)
	h := &Host{}
	passed, report, err := h.RunFactoryChecks(t.Context(), repo, "factory/e1", "main", []string{"touch leftover.txt"})
	if err != nil || passed || !strings.Contains(report, "changed while the checks ran") {
		t.Fatalf("leftover file = %v %v:\n%s", passed, err, report)
	}
	passed, report, err = h.RunFactoryChecks(t.Context(), repo, "factory/e1", "main", []string{"true"})
	if err != nil || passed || !strings.Contains(report, "uncommitted changes before the checks ran") {
		t.Fatalf("dirty before = %v %v:\n%s", passed, err, report)
	}
}

// factoryCheckCommitFiles writes and commits the given files on the
// factory/e1 branch.
func factoryCheckCommitFiles(t *testing.T, repo string, files ...[2]string) {
	t.Helper()
	for _, f := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(repo, f[0])), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, f[0]), []byte(f[1]), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"add", "-A"}, {"-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "-m", "files"}} {
		if out, err := gitexec.Command(t.Context(), append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}

const factoryCheckNoise = "noise noise noise\n"

// TestRunFactoryChecksReportsIncompleteIntegrityScan covers the owner
// boundary: a patch past the stream budget must report an incomplete
// scan, keep the red flags seen before the cut, and never claim an
// all-clear.
func TestRunFactoryChecksReportsIncompleteIntegrityScan(t *testing.T) {
	repo := factoryCheckRepo(t)
	factoryCheckCommitFiles(t, repo,
		[2]string{"Makefile", "test:\n\ttrue\n"},
		[2]string{"z_noise.txt", strings.Repeat(factoryCheckNoise, 200_000)})
	passed, report, err := (&Host{}).RunFactoryChecks(t.Context(), repo, "factory/e1", "main", []string{"true"})
	if err != nil || !passed {
		t.Fatalf("checks = %v %v", passed, err)
	}
	for _, want := range []string{"Test-integrity scan incomplete", "changed check configuration Makefile"} {
		if !strings.Contains(report, want) {
			t.Errorf("report missing %q:\n%s", want, report)
		}
	}
	if strings.Contains(report, "Test-integrity scan: no deleted tests") {
		t.Errorf("incomplete scan claimed an all-clear:\n%s", report)
	}
}

// TestRunFactoryChecksIncompleteIntegrityScanWithoutFlags covers the
// branch where the cut leaves no flags at all: an empty partial result
// is not proof of a clean branch.
func TestRunFactoryChecksIncompleteIntegrityScanWithoutFlags(t *testing.T) {
	repo := factoryCheckRepo(t)
	factoryCheckCommitFiles(t, repo,
		[2]string{"z_noise.txt", strings.Repeat(factoryCheckNoise, 200_000)})
	_, report, err := (&Host{}).RunFactoryChecks(t.Context(), repo, "factory/e1", "main", []string{"true"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(report, "Test-integrity scan incomplete") || !strings.Contains(report, "not established") {
		t.Errorf("report hides the incomplete scan:\n%s", report)
	}
	if strings.Contains(report, "Test-integrity scan: no deleted tests") {
		t.Errorf("incomplete scan claimed an all-clear:\n%s", report)
	}
}

func TestFactoryCheckEnvWithholdsOcmanSecrets(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "leak-gh")
	t.Setenv("OCMAN_AUTH_PASSWORD", "leak-pw")
	t.Setenv("FACTORY_CHECK_KEEP", "kept")
	repo := factoryCheckRepo(t)
	_, report, err := (&Host{}).RunFactoryChecks(t.Context(), repo, "factory/e1", "main", []string{"env | grep -E 'leak|FACTORY_CHECK_KEEP'"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(report, "=leak-") || !strings.Contains(report, "FACTORY_CHECK_KEEP=kept") {
		t.Fatalf("environment leaked or dropped too much:\n%s", report)
	}
}
