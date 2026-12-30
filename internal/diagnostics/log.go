package diagnostics

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strconv"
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
	{regexp.MustCompile(`\b(lookup )[^\s:"\\]+`), "${1}[host]"},
	{regexp.MustCompile(`(?i)((?:api[_-]?key|token|secret|password|passwd|authorization|cookie)\\*["']?\s*[:=]\s*)(?:\\*"[^"\\]*\\*"|'[^']*'|[^\s"'\\,;&}]+)`), "$1[redacted]"},
}

// connectionID matches a connection's ID, also inside a path or an error, and
// the type that the log line may already give after it.
var connectionID = regexp.MustCompile(`\bcnx_[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}\b("? \w*platform_type=)?`)

// nameConnections adds the kind after each known connection ID in the log.
func nameConnections(text string, known []Platform) string {
	kinds := map[string]string{}
	for _, p := range known {
		// The platforms of a remote have the remote's ID in front.
		kinds[p.ID[strings.LastIndex(p.ID, ":")+1:]] = p.Kind
	}
	return connectionID.ReplaceAllStringFunc(text, func(match string) string {
		kind, ok := kinds[match]
		if !ok { // unknown, or the line names the type itself
			return match
		}
		return match + "(" + kind + ")"
	})
}

// ipPort matches the network addresses in connection errors.
var ipPort = regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}:\d{1,5}\b|\[[0-9A-Fa-f:.]*:[0-9A-Fa-f:.]*(?:%[\w.-]+)?\]:\d{1,5}\b`)

// redactIPPort keeps addresses that name no machine, such as a local OpenCode's.
func redactIPPort(match string) string {
	addr, err := netip.ParseAddrPort(match)
	if err != nil || addr.Addr().IsLoopback() || addr.Addr().IsUnspecified() {
		return match
	}
	return "[address]"
}

// remoteMask replaces the address and names of each remote with its number in
// the report, also inside the text of an error.
func remoteMask(remotes []Remote) func(string) string {
	numbers := map[string]string{}
	add := func(value string, number int) {
		value = strings.ToLower(strings.TrimSpace(strings.ToValidUTF8(value, "")))
		if ip, err := netip.ParseAddr(value); value == "" || value == "localhost" || err == nil && ip.IsLoopback() {
			return
		}
		if _, taken := numbers[value]; !taken {
			numbers[value] = fmt.Sprintf("[remote %d]", number)
		}
	}
	for i, r := range remotes {
		target := r.Address
		if _, after, ok := strings.Cut(target, "://"); ok {
			target = after
		}
		host := target
		if h, _, err := net.SplitHostPort(target); err == nil {
			host = h
		}
		add(host, i+1)
		if _, masked := numbers[strings.ToLower(host)]; masked {
			add(r.Address, i+1)
			add(target, i+1)
		}
		for _, name := range r.Names {
			add(name, i+1)
			quoted := strconv.Quote(name) // as the log writes it
			add(quoted[1:len(quoted)-1], i+1)
		}
	}
	if len(numbers) == 0 {
		return func(text string) string { return text }
	}
	// Longest first, so that a name inside an address does not split it.
	values := slices.SortedFunc(maps.Keys(numbers), func(a, b string) int {
		return cmp.Or(cmp.Compare(len(b), len(a)), cmp.Compare(a, b))
	})
	for i, value := range values {
		// Whole words only: a machine named "box" must not change "inbox".
		pattern := regexp.QuoteMeta(value)
		if wordByte(value[0]) {
			pattern = `\b` + pattern
		}
		if wordByte(value[len(value)-1]) {
			pattern += `\b`
		}
		values[i] = pattern
	}
	pattern := regexp.MustCompile(`(?i)` + strings.Join(values, "|"))
	return func(text string) string {
		return pattern.ReplaceAllStringFunc(text, func(match string) string {
			if label, ok := numbers[strings.ToLower(match)]; ok {
				return label
			}
			return "[remote]" // case folding outside ToLower
		})
	}
}

func wordByte(b byte) bool {
	return b == '_' || '0' <= b && b <= '9' || 'a' <= b && b <= 'z'
}

func redact(text string) string {
	if home, err := os.UserHomeDir(); err == nil && len(home) > 1 {
		text = strings.ReplaceAll(text, home, "~")
	}
	for _, r := range redactions {
		text = r.pattern.ReplaceAllString(text, r.replacement)
	}
	return ipPort.ReplaceAllStringFunc(text, redactIPPort)
}
