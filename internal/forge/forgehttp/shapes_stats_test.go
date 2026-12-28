package forgehttp

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPRStats(t *testing.T) {
	t.Parallel()
	var single, listed PR
	if err := json.Unmarshal([]byte(`{"created_at":"2026-05-20T10:00:00Z","additions":12,"deletions":0}`), &single); err != nil {
		t.Fatal(err)
	}
	pr := single.ToForge("github.com", "o/r", false)
	if pr.CreatedAt.Day() != 20 || *pr.Additions != 12 || *pr.Deletions != 0 {
		t.Fatalf("pr=%+v", pr)
	}
	// Lists omit the line counts; unknown must not become zero.
	out, err := json.Marshal(listed.ToForge("github.com", "o/r", false))
	if err != nil || strings.Contains(string(out), "additions") || strings.Contains(string(out), "createdAt") {
		t.Fatalf("%s %v", out, err)
	}
}
