package git

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"strings"

	"github.com/ocman/ocman/internal/gitexec"
)

// Streaming diff output. A full `git diff` can be hundreds of megabytes;
// buffering it whole to apply the caps afterwards bounds the response but
// not the peak heap. These helpers parse the output as it arrives and
// stop the process once the stream passes a byte budget.

// errOutputBudget marks that a stream passed its byte budget (or carried
// a single line past it). Callers translate it into a truncated result.
var errOutputBudget = errors.New("git output byte budget exceeded")

// budgetReader caps the bytes read from an upstream reader at budget and
// then fails with errOutputBudget. It never holds data: bytes counted at
// the Read boundary bound what any downstream scanner can buffer.
type budgetReader struct {
	r      io.Reader
	used   int
	budget int
}

func (b *budgetReader) Read(p []byte) (int, error) {
	if b.used >= b.budget {
		return 0, errOutputBudget
	}
	if remain := b.budget - b.used; len(p) > remain {
		p = p[:remain]
	}
	n, err := b.r.Read(p)
	b.used += n
	return n, err
}

// scanBudget runs fn over each line of r, returning errOutputBudget when
// the stream passed the budget or a whole line did not fit in it. Lines
// split on LF only, so a CR kept inside the line survives (the buffered
// `strings.Split(s, "\n")` path preserved it). Unterminated trailing
// content — a cutoff fragment from a killed writer — is discarded, never
// fed to the parser as a line.
func scanBudget(r io.Reader, budget int, fn func(line string)) error {
	bufSize := 64 << 10
	if budget < bufSize {
		bufSize = budget
	}
	br := &budgetReader{r: r, budget: budget}
	sc := bufio.NewScanner(br)
	sc.Buffer(make([]byte, bufSize), budget)
	sc.Split(func(data []byte, atEOF bool) (int, []byte, error) {
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			return i + 1, data[:i], nil
		}
		if atEOF {
			return len(data), nil, nil
		}
		return 0, nil, nil
	})
	for sc.Scan() {
		fn(sc.Text())
	}
	err := sc.Err()
	if errors.Is(err, bufio.ErrTooLong) {
		return errOutputBudget
	}
	if err != nil {
		return err
	}
	// The upstream ended exactly at the budget: more output may have
	// existed, so treat the scan as cut even though no error surfaced.
	if br.used >= br.budget {
		return errOutputBudget
	}
	return nil
}

// streamDiffBudget bounds the raw `git diff` bytes we consume. The
// response carries at most totalDiffCap of diff bodies plus a per-file
// marker; the perFileDiffCap slack keeps a diff whose parsed bodies fit
// today's cap from being newly cut by the streaming budget.
const streamDiffBudget = totalDiffCap + perFileDiffCap

// streamDiff runs `git -C <dir> <args...>` and parses its unified-diff
// stdout incrementally, stopping the process at the byte budget. The
// per-file parse and caps match parseUnifiedDiff exactly for every
// section the stream delivered whole; truncated reports the stream cut,
// in which case the final section may be partial.
func streamDiff(ctx context.Context, dir string, args ...string) (files []DiffFile, truncated bool, err error) {
	full := append([]string{"-C", dir}, args...)
	var cur *sectionParser
	err = gitexec.Command(ctx, full...).Stream(func(r io.Reader) error {
		serr := scanBudget(r, streamDiffBudget, func(line string) {
			if strings.HasPrefix(line, "diff --git ") {
				if cur != nil {
					files = append(files, cur.result())
				}
				cur = newSectionParser(line)
			} else if cur != nil {
				cur.feed(line)
			}
		})
		if errors.Is(serr, errOutputBudget) {
			truncated = true
			return gitexec.ErrStopStream
		}
		return serr
	})
	if cur != nil {
		files = append(files, cur.result())
	}
	if err != nil {
		return nil, truncated, err
	}
	return files, truncated, nil
}

// sectionParser parses one `diff --git ...` block fed line by line, so
// streaming callers never hold more than one file's capped body.
type sectionParser struct {
	f       DiffFile
	oldPath string
	body    []string
	bodyLen int
	cut     bool
	hunk    hunkTracker
}

// newSectionParser starts a section at its `diff --git ...` header. The
// status detection is best-effort but covers the common cases git emits.
// The default path comes from `diff --git a/<old> b/<new>`: the
// `+++ b/<path>` header typically agrees with `b/<new>`, but the
// `diff --git` line is more reliable for renames.
func newSectionParser(header string) *sectionParser {
	oldPath, newPath := pathsFromDiffHeader(header)
	return &sectionParser{
		f:       DiffFile{Path: newPath, Status: "modified"},
		oldPath: oldPath,
		body:    []string{header},
		bodyLen: len(header) + 1,
	}
}

func (p *sectionParser) feed(line string) {
	switch {
	case p.hunk.inHunk():
		switch p.hunk.consume(line) {
		case '+':
			p.f.Additions++
		case '-':
			p.f.Deletions++
		}
	case p.hunk.start(line):
	case p.hunk.seen:
		// Between or after hunks only another hunk header is
		// meaningful; file headers precede the first hunk.
	case strings.HasPrefix(line, "new file mode "):
		p.f.Status = "added"
	case strings.HasPrefix(line, "deleted file mode "):
		p.f.Status = "deleted"
	case strings.HasPrefix(line, "rename from "):
		p.f.Status = "renamed"
		p.f.OldPath = unquoteGitPath(strings.TrimPrefix(line, "rename from "))
	case strings.HasPrefix(line, "rename to "):
		p.f.Status = "renamed"
		p.f.Path = unquoteGitPath(strings.TrimPrefix(line, "rename to "))
	case strings.HasPrefix(line, "Binary files "):
		p.f.IsBinary = true
	case strings.HasPrefix(line, "+++ "):
		// Trust the +++ header for the new path; it is
		// unambiguous where the `diff --git` line is not
		// (an unquoted path containing " b/").
		if path, ok := diffHeaderPath(line[len("+++ "):], "b/"); ok {
			p.f.Path = path
		}
	case strings.HasPrefix(line, "--- "):
		if path, ok := diffHeaderPath(line[len("--- "):], "a/"); ok {
			p.oldPath = path
		}
	}
	// Per-file truncation. We still keep counting +/- after
	// the cap so the totals reflect reality even when the
	// rendered hunk is partial.
	if !p.cut {
		p.bodyLen += len(line) + 1
		if p.bodyLen > perFileDiffCap {
			p.body = append(p.body, truncationMarker)
			p.cut = true
		} else {
			p.body = append(p.body, line)
		}
	}
}

func (p *sectionParser) result() DiffFile {
	f := p.f
	// For renames the *new* path is what the UI primarily shows;
	// preserve the old one for context.
	if f.Status == "renamed" && f.OldPath == "" {
		f.OldPath = p.oldPath
	}
	if f.IsBinary {
		// Don't ship the synthetic body for binaries — it's all
		// metadata, no useful diff.
		f.Diff = ""
	} else {
		f.Diff = strings.Join(p.body, "\n")
	}
	return f
}

// parseFileSection parses one `diff --git ...` block held whole in
// section, its first line the header.
func parseFileSection(section []string) DiffFile {
	p := newSectionParser(section[0])
	for _, line := range section[1:] {
		p.feed(line)
	}
	return p.result()
}
