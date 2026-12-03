package git

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestScanBudget(t *testing.T) {
	t.Run("under budget delivers every line", func(t *testing.T) {
		r := strings.NewReader("one\ntwo\n")
		var lines []string
		if err := scanBudget(r, 4096, func(line string) { lines = append(lines, line) }); err != nil {
			t.Fatalf("scanBudget: %v", err)
		}
		if want := []string{"one", "two"}; !reflect.DeepEqual(lines, want) {
			t.Errorf("lines = %q, want %q", lines, want)
		}
	})
	t.Run("carriage returns survive", func(t *testing.T) {
		r := strings.NewReader("one\r\ntwo\r\n")
		var lines []string
		if err := scanBudget(r, 4096, func(line string) { lines = append(lines, line) }); err != nil {
			t.Fatalf("scanBudget: %v", err)
		}
		if want := []string{"one\r", "two\r"}; !reflect.DeepEqual(lines, want) {
			t.Errorf("lines = %q, want %q", lines, want)
		}
	})
	t.Run("over budget stops at the budget", func(t *testing.T) {
		r := strings.NewReader(strings.Repeat("x", 100) + "\n" + strings.Repeat("y", 100))
		var seen int
		err := scanBudget(r, 128, func(string) { seen++ })
		if !errors.Is(err, errOutputBudget) {
			t.Fatalf("err = %v, want errOutputBudget", err)
		}
	})
	t.Run("line longer than budget stops", func(t *testing.T) {
		r := strings.NewReader(strings.Repeat("x", 8192))
		err := scanBudget(r, 1024, func(string) {})
		if !errors.Is(err, errOutputBudget) {
			t.Fatalf("err = %v, want errOutputBudget", err)
		}
	})
	t.Run("clean EOF mid-line discards the fragment", func(t *testing.T) {
		// A killed writer can close the pipe mid-line; the fragment
		// must never reach the parser as a (partial) header line.
		r := strings.NewReader("one\npartial frag")
		var lines []string
		if err := scanBudget(r, 4096, func(line string) { lines = append(lines, line) }); err != nil {
			t.Fatalf("scanBudget: %v", err)
		}
		if want := []string{"one"}; !reflect.DeepEqual(lines, want) {
			t.Errorf("lines = %q, want %q", lines, want)
		}
	})
	t.Run("budget hit exactly at EOF still reports the cut", func(t *testing.T) {
		// EOF arriving in the same Read that exhausts the budget must
		// not masquerade as a complete scan.
		r := &eofReader{data: []byte("one\nfrag")}
		err := scanBudget(r, 8, func(string) {})
		if !errors.Is(err, errOutputBudget) {
			t.Fatalf("err = %v, want errOutputBudget", err)
		}
	})
}

// eofReader delivers its data in one Read that also signals EOF.
type eofReader struct{ data []byte }

func (e *eofReader) Read(p []byte) (int, error) {
	n := copy(p, e.data)
	e.data = nil
	return n, io.EOF
}

func TestBudgetReaderClampsRead(t *testing.T) {
	r := &budgetReader{r: strings.NewReader("hello world"), budget: 5}
	buf := make([]byte, 4096)
	n, err := r.Read(buf)
	if n != 5 || err != nil {
		t.Fatalf("Read = %d, %v, want 5, nil", n, err)
	}
	if _, err := r.Read(buf[:10]); !errors.Is(err, errOutputBudget) {
		t.Errorf("Read at budget = %v, want errOutputBudget", err)
	}
}

// TestGetDiff_StreamBudgetTruncatesHugeDiff is the regression test for the
// unbounded buffering of `git diff` output: a working-tree diff far larger
// than the response caps must be reported as truncated (the diff was cut
// short by the stream budget, not just trimmed after full buffering) and
// must not allocate a copy of the whole patch.
func TestGetDiff_StreamBudgetTruncatesHugeDiff(t *testing.T) {
	dir := t.TempDir()
	gitInit(t, dir)
	// ~8.8 MB of added content: several times totalDiffCap, so the old
	// full-buffer path peaked at multiple copies of the whole diff.
	body := strings.Repeat("filler line with some text\n", 400_000)
	if err := os.WriteFile(filepath.Join(dir, "big.txt"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	// Stage so `git diff HEAD` shows it as an added file.
	gitRun(t, dir, "add", "big.txt")

	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	d, err := GetDiff(context.Background(), dir, DiffOptions{Force: true})
	if err != nil {
		t.Fatalf("GetDiff: %v", err)
	}
	runtime.ReadMemStats(&after)
	allocated := after.TotalAlloc - before.TotalAlloc

	if !d.Truncated {
		t.Errorf("Truncated = false, want true: diff exceeds the stream budget")
	}
	total := 0
	for _, f := range d.Files {
		if len(f.Diff) > perFileDiffCap+len(truncationMarker) {
			t.Errorf("%s body = %d bytes, want <= per-file cap %d + marker",
				f.Path, len(f.Diff), perFileDiffCap)
		}
		total += len(f.Diff)
	}
	if total > totalDiffCap {
		t.Errorf("response bodies = %d bytes, want <= totalDiffCap %d", total, totalDiffCap)
	}
	if d.Files == nil {
		t.Error("Files must stay non-nil so JSON marshals [] not null")
	}
	// The old path buffered the diff several times over (stdout bytes,
	// string copy, split lines, section slices): ~3x the diff size or
	// more, well past this budget. Streaming caps retention near
	// totalDiffCap plus one scanner buffer.
	const allocBudget = 15 << 20
	if allocated > allocBudget {
		t.Errorf("GetDiff allocated %d bytes for a %d-byte diff, want <= %d: output was buffered whole",
			allocated, len(body), allocBudget)
	}
}

// TestFactoryDiffRedFlagsCapsPatch checks that a patch past the byte
// budget keeps the red flags found before the cut instead of erroring or
// buffering the whole diff.
func TestFactoryDiffRedFlagsCapsPatch(t *testing.T) {
	ctx := context.Background()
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
	gitRun(t, repo, "add", ".")
	gitRun(t, repo, "commit", "-m", "init")

	created, err := CreateWorktree(ctx, CreateWorktreeRequest{RepoRoot: repo, Branch: "factory/big", NewBranch: true, BaseRef: "main"})
	if err != nil {
		t.Fatal(err)
	}
	// A real red flag first, then noise that pushes the patch past
	// totalDiffCap (alphabetically last, so the stream is cut there).
	write(created.Path, "pkg/a_test.go", "package pkg\n\nfunc TestA(t *testing.T) { t.Skip(\"later\") }\n")
	write(created.Path, "Makefile", "test:\n\ttrue\n")
	write(created.Path, "z_noise.txt", strings.Repeat("noise noise noise\n", 200_000))
	gitRun(t, created.Path, "add", "-A")
	gitRun(t, created.Path, "commit", "-m", "big")

	flags, partial, err := FactoryDiffRedFlags(ctx, created.Path, "main")
	if err != nil {
		t.Fatalf("FactoryDiffRedFlags: %v", err)
	}
	if !partial {
		t.Error("partial = false, want true: the patch exceeds the budget")
	}
	got := strings.Join(flags, "\n")
	for _, want := range []string{"changed check configuration Makefile", "pkg/a_test.go adds", "t.Skip"} {
		if !strings.Contains(got, want) {
			t.Errorf("flags missing %q:\n%s", want, got)
		}
	}
}

// TestStreamDiff_MatchesBufferedParse pins behavior compatibility: for a
// diff under the budget the streamed parse must equal the buffered parse.
func TestStreamDiff_MatchesBufferedParse(t *testing.T) {
	dir := t.TempDir()
	gitInit(t, dir)
	write := func(name string, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("gone.txt", "bye\n")
	gitRun(t, dir, "add", "gone.txt")
	gitRun(t, dir, "commit", "-m", "gone")
	write("foo.txt", "hello\nworld\n")
	write("new.txt", "brand new\n")
	gitRun(t, dir, "add", "new.txt")
	if err := os.Remove(filepath.Join(dir, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	write("blob.bin", "\x00\x01\x02\x03")
	// A CRLF file: the buffered path splits on LF and keeps the CR,
	// the stream must not drop it.
	write("crlf.txt", "one\r\ntwo\r\n")
	gitRun(t, dir, "add", "crlf.txt")
	gitRun(t, dir, "commit", "-m", "crlf")
	write("crlf.txt", "one\r\ntwo\r\nthree\r\n")

	args := []string{"diff", "HEAD", "--no-color", "--no-ext-diff", "--find-renames"}
	buf, err := gitOutput(context.Background(), dir, args...)
	if err != nil {
		t.Fatalf("git diff: %v", err)
	}
	want := parseUnifiedDiff(buf)
	got, truncated, err := streamDiff(context.Background(), dir, args...)
	if err != nil {
		t.Fatalf("streamDiff: %v", err)
	}
	if truncated {
		t.Error("truncated = true for a small diff")
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("streamed parse differs from buffered parse:\ngot  %+v\nwant %+v", got, want)
	}
}

// TestStreamDiff_CutsOversizedDiff checks the stream budget stops the
// process: the parse is reported truncated, and the sections delivered
// before the cut still parse with capped bodies.
func TestStreamDiff_CutsOversizedDiff(t *testing.T) {
	dir := t.TempDir()
	gitInit(t, dir)
	big := strings.Repeat("filler line with some text\n", 400_000)
	if err := os.WriteFile(filepath.Join(dir, "big.txt"), []byte(big), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, dir, "add", "big.txt")

	files, truncated, err := streamDiff(context.Background(), dir,
		"diff", "HEAD", "--no-color", "--no-ext-diff", "--find-renames")
	if err != nil {
		t.Fatalf("streamDiff: %v", err)
	}
	if !truncated {
		t.Error("truncated = false, want true")
	}
	if len(files) != 1 || files[0].Path != "big.txt" {
		t.Fatalf("files = %+v, want one big.txt section", files)
	}
	f := files[0]
	if f.Status != "added" || len(f.Diff) > perFileDiffCap+len(truncationMarker) {
		t.Errorf("big.txt = status %q body %d bytes, want added with a per-file-capped body",
			f.Status, len(f.Diff))
	}
	if !strings.Contains(f.Diff, truncationMarker) {
		t.Error("per-file truncation marker missing from the capped body")
	}
	if f.Additions == 0 {
		t.Error("Additions = 0, want the lines seen before the cut counted")
	}
}

// TestStreamDiff_NoHeadFails: without HEAD the command itself must
// report an error so runDiff can fall back to the empty tree.
func TestStreamDiff_NoHeadFails(t *testing.T) {
	dir := t.TempDir()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	gitRun(t, dir, "init", "--initial-branch=main")
	if _, _, err := streamDiff(context.Background(), dir, "diff", "HEAD", "--no-color"); err == nil {
		t.Fatal("streamDiff on a headless repo = nil error, want failure")
	}
	// GetDiff must ride that error into the empty-tree fallback and
	// show staged files as additions.
	if err := os.WriteFile(filepath.Join(dir, "early.txt"), []byte("first\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, dir, "add", "early.txt")
	d, err := GetDiff(context.Background(), dir, DiffOptions{Force: true})
	if err != nil {
		t.Fatalf("GetDiff on fresh repo: %v", err)
	}
	if len(d.Files) != 1 || d.Files[0].Path != "early.txt" || d.Files[0].Status != "added" {
		t.Errorf("files = %+v, want early.txt added", d.Files)
	}
}

