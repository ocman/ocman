package claudeprovider

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const appendedPrompt = `{"type":"user","uuid":"appended","timestamp":"2026-11-02T10:00:05Z","message":{"role":"user","content":"appended prompt"}}` + "\n"

func sha256Hex(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func TestPrefixHasherMatchesWholePrefixHash(t *testing.T) {
	raw := []byte(strings.Repeat("0123456789abcdef", 8192))
	size := int64(len(raw))
	for _, tc := range []struct {
		name string
		ends []int64
		read int64
	}{
		{"empty", []int64{0}, 0},
		{"grow", []int64{1, 70000, size}, size},
		{"unchanged", []int64{size, size}, size},
		{"shrink restarts", []int64{size, 100}, size + 100},
		{"past the end recovers", []int64{size + 1, size}, 2 * size},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newPrefixHasher(bytes.NewReader(raw))
			for _, end := range tc.ends {
				want := ""
				if end <= size {
					want = sha256Hex(raw[:end])
				}
				if got := p.digest(end); got != want {
					t.Fatalf("digest(%d) = %q, want %q", end, got, want)
				}
			}
			if p.read != tc.read {
				t.Fatalf("hashed %d bytes, want %d", p.read, tc.read)
			}
		})
	}
}

func TestPrefixHasherRejectsReadErrors(t *testing.T) {
	f, err := os.Create(filepath.Join(t.TempDir(), "transcript"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("content"); err != nil {
		t.Fatal(err)
	}
	p := newPrefixHasher(f)
	if p.digest(3) == "" {
		t.Fatal("readable prefix has no digest")
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if got := p.digest(7); got != "" {
		t.Fatalf("unreadable prefix produced digest %q", got)
	}
}

func appendFile(t *testing.T, path, text string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString(text)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		t.Fatal(err)
	}
}

func savedIndexCursor(t *testing.T, x *Index, path string) indexCursor {
	t.Helper()
	var raw string
	if err := x.db.QueryRow(`SELECT data FROM index_cursor WHERE path=?`, path).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var c indexCursor
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestAppendHashesTranscriptOncePerCursor(t *testing.T) {
	x, path, _ := middleEditFixture(t)
	h := &HistoryReader{index: x}
	_, cursor, err := h.Delta(t.Context(), mainID, "")
	if err != nil {
		t.Fatal(err)
	}
	appendFile(t, path, appendedPrompt)
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	before := x.hashedBytes.Load()
	if err := x.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := x.hashedBytes.Load() - before; n != st.Size() {
		t.Errorf("index append hashed %d bytes, want one pass over %d", n, st.Size())
	}

	before = x.hashedBytes.Load()
	snapshot, _, err := h.Delta(t.Context(), mainID, cursor)
	if err != nil || !snapshot.Partial {
		t.Fatalf("append was not resumed: %+v %v", snapshot, err)
	}
	if n := x.hashedBytes.Load() - before; n != st.Size() {
		t.Errorf("history append hashed %d bytes, want one pass over %d", n, st.Size())
	}
}

// Every way a transcript can change must yield the right resume decision and
// cursors whose digest equals an independent hash of the current prefix.
func TestTranscriptChangesKeepCursorsExact(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(raw []byte) []byte
		resume bool
	}{
		{"append", func(raw []byte) []byte { return append(raw, appendedPrompt...) }, true},
		{"append partial line", func(raw []byte) []byte { return append(raw, `{"type":"user"`...) }, true},
		{"older edit then growth", func(raw []byte) []byte {
			return append(bytes.ReplaceAll(raw, []byte("middle reply"), []byte("edited reply")), appendedPrompt...)
		}, false},
		{"same-size rewrite", func(raw []byte) []byte {
			return bytes.ReplaceAll(raw, []byte("middle reply"), []byte("edited reply"))
		}, false},
		{"truncation", func(raw []byte) []byte { return raw[:bytes.LastIndexByte(raw[:len(raw)-1], '\n')+1] }, false},
		{"growth with fewer complete lines", func(raw []byte) []byte {
			return append([]byte(appendedPrompt), bytes.Repeat([]byte("x"), len(raw))...)
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x, path, raw := middleEditFixture(t)
			h := &HistoryReader{index: x}
			_, cursor, err := h.Delta(t.Context(), mainID, "")
			if err != nil {
				t.Fatal(err)
			}
			changed := tc.change(bytes.Clone(raw))
			if err := os.WriteFile(path, changed, 0600); err != nil {
				t.Fatal(err)
			}
			later := time.Now().Add(time.Minute)
			if err := os.Chtimes(path, later, later); err != nil {
				t.Fatal(err)
			}
			if err := x.Sync(t.Context()); err != nil {
				t.Fatal(err)
			}
			assertIndexMatchesFull(t, x, path)
			index := savedIndexCursor(t, x, path)
			if want := sha256Hex(changed[:index.End]); index.Prefix != want {
				t.Errorf("index digest %s, want %s", index.Prefix, want)
			}
			snapshot, next, err := h.Delta(t.Context(), mainID, cursor)
			if err != nil {
				t.Fatal(err)
			}
			if snapshot.Partial != tc.resume {
				t.Errorf("resumed = %v, want %v", snapshot.Partial, tc.resume)
			}
			var history transcriptCursor
			if err := json.Unmarshal([]byte(next), &history); err != nil {
				t.Fatal(err)
			}
			if want := sha256Hex(changed[:history.End]); history.Prefix != want {
				t.Errorf("history digest %s, want %s", history.Prefix, want)
			}
		})
	}
}

// Size and mtime can miss an edit between validation and cursor creation. The
// cursor must then describe the validated content, so the next read rejects it.
func TestEditAfterValidationInvalidatesNextCursor(t *testing.T) {
	x, path, raw := middleEditFixture(t)
	h := &HistoryReader{index: x}
	_, saved, err := h.Delta(t.Context(), mainID, "")
	if err != nil {
		t.Fatal(err)
	}
	var cursor transcriptCursor
	if err := json.Unmarshal([]byte(saved), &cursor); err != nil {
		t.Fatal(err)
	}
	e, err := x.get(t.Context(), mainID)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	children, err := x.children(t.Context(), mainID)
	if err != nil {
		t.Fatal(err)
	}
	prefix := newPrefixHasher(f)
	if !cursor.valid(prefix, st, e, children) {
		t.Fatal("unchanged transcript was rejected")
	}
	if _, err := f.WriteAt([]byte("edited"), int64(bytes.Index(raw, []byte("middle reply")))); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, st.ModTime(), st.ModTime()); err != nil {
		t.Fatal(err)
	}
	next, err := h.nextCursor(t.Context(), prefix, st, e, children, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(next), &cursor); err != nil {
		t.Fatal(err)
	}
	if cursor.valid(newPrefixHasher(f), st, e, children) {
		t.Fatal("an edit during the read was accepted as validated content")
	}
}

// BenchmarkTranscriptAppend measures one small append to a 32 MiB transcript.
func BenchmarkTranscriptAppend(b *testing.B) {
	path := filepath.Join(b.TempDir(), "projects", "-repo", mainID+".jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		b.Fatal(err)
	}
	var raw bytes.Buffer
	for i := 0; raw.Len() < 32<<20; i++ {
		fmt.Fprintf(&raw, `{"type":"user","uuid":"u-%d","timestamp":"2026-11-02T10:00:00Z","message":{"role":"user","content":"%s"}}`+"\n", i, strings.Repeat("x", 4096))
	}
	if err := os.WriteFile(path, raw.Bytes(), 0600); err != nil {
		b.Fatal(err)
	}
	projects := filepath.Dir(filepath.Dir(path))
	x, err := OpenIndex(filepath.Join(b.TempDir(), "index.db"), filepath.Dir(projects))
	if err != nil {
		b.Fatal(err)
	}
	defer x.Close()
	if err := x.Sync(b.Context()); err != nil {
		b.Fatal(err)
	}
	h := &HistoryReader{index: x}
	_, history, err := h.Delta(b.Context(), mainID, "")
	if err != nil {
		b.Fatal(err)
	}
	_, saved, _, err := scanIndex(path, projects, nil)
	if err != nil {
		b.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		b.Fatal(err)
	}
	_, err = f.WriteString(appendedPrompt)
	_ = f.Close()
	if err != nil {
		b.Fatal(err)
	}
	if err := x.Sync(b.Context()); err != nil {
		b.Fatal(err)
	}
	b.Run("index", func(b *testing.B) {
		for b.Loop() {
			if _, _, delta, err := scanIndex(path, projects, saved); err != nil || !delta {
				b.Fatal(delta, err)
			}
		}
	})
	b.Run("history", func(b *testing.B) {
		for b.Loop() {
			if snapshot, _, err := h.Delta(b.Context(), mainID, history); err != nil || !snapshot.Partial {
				b.Fatal(snapshot, err)
			}
		}
	})
}
