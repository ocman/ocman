package diagnostics

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"regexp"
	"strings"
)

// maxLogBytes keeps the report small enough to attach to an issue.
const maxLogBytes = 1 << 20

// tailLog returns the newest whole lines, at most limit bytes. It continues in
// the file that rotation moved aside when the current one is short.
func tailLog(path string, limit int64) (string, error) {
	current, err := tailFile(path, limit)
	if err != nil {
		return "", err
	}
	if rest := limit - int64(len(current)); rest > 0 {
		older, err := tailFile(path+".1", rest)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return current, err
		}
		return older + current, nil
	}
	return current, nil
}

func tailFile(path string, limit int64) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", err
	}
	// One byte earlier shows whether the cut falls on a line boundary.
	start := max(0, fi.Size()-limit-1)
	b, err := io.ReadAll(io.NewSectionReader(f, start, fi.Size()-start))
	if err != nil {
		return "", err
	}
	text := string(b)
	if start > 0 {
		_, text, _ = strings.Cut(text, "\n")
	}
	return text, nil
}

// redactions remove credentials by shape. Log lines should not hold any, but an
// error from another program can quote one. Values can be inside escaped JSON.
var redactions = []struct {
	pattern     *regexp.Regexp
	replacement string
}{
	{regexp.MustCompile(`://[^/\s@"']+@`), "://[redacted]@"},
	{regexp.MustCompile(`(https?://[^\s"'?#\\]+)[?#][^\s"'\\]+`), "$1?[redacted]"},
	{regexp.MustCompile(`(?i)\b(bearer|basic)\s+[a-z0-9._~+/=-]{8,}`), "$1 [redacted]"},
	{regexp.MustCompile(`\b(?:sk-[\w-]{16,}|gh[pousr]_\w{20,}|github_pat_\w{20,}|glpat-[\w-]{16,}|xox[a-z]-[\w-]{10,}|AKIA[0-9A-Z]{16}|eyJ[\w-]{8,}\.[\w-]+\.[\w-]+)`), "[redacted]"},
	{regexp.MustCompile(`(?i)((?:api[_-]?key|token|secret|password|passwd|authorization|cookie)\\*["']?\s*[:=]\s*)(?:\\*"[^"\\]*\\*"|'[^']*'|[^\s"'\\,;&}]+)`), "$1[redacted]"},
}

func redact(text string) string {
	if home, err := os.UserHomeDir(); err == nil && len(home) > 1 {
		text = strings.ReplaceAll(text, home, "~")
	}
	for _, r := range redactions {
		text = r.pattern.ReplaceAllString(text, r.replacement)
	}
	return text
}
