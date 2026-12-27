package db

import (
	"slices"
	"testing"
	"time"
)

// Tests for the directory-prefix filter (`dir` argument) added across the
// five aggregation functions. The filter implements AD-7 from
// spec/stats-project-filter/architecture.md:
//
//	directory == dir  OR  directory startsWith (dir + '/')
//
// The critical edge case the implementation MUST handle correctly is
// the sibling-prefix trap: scope `/repo/foo` must NOT match `/repo/foobar`.
// We seed every test with that pair to prove it.

// seedDirFilter inserts three sessions with directories chosen to exercise
// the prefix filter:
//
//   - /repo/foo            — exact match for the scope
//   - /repo/foo/sub        — descendant of the scope (matches)
//   - /repo/foobar         — sibling-prefix (must NOT match scope=/repo/foo)
//   - /elsewhere           — unrelated (must NOT match)
//
// Each session has one assistant message with distinct token counts so the
// caller can verify which sessions were included by summing tokens.
func seedDirFilter(t *testing.T, db *DB) {
	t.Helper()
	now := time.Now().UnixMilli()
	insertSession(t, db, "s_exact", "Exact", "/repo/foo", now, now)
	insertSession(t, db, "s_desc", "Descendant", "/repo/foo/sub", now, now)
	insertSession(t, db, "s_sib", "Sibling", "/repo/foobar", now, now)
	insertSession(t, db, "s_other", "Other", "/elsewhere", now, now)

	mk := func(id, sess string, in, out int) {
		insertMessage(t, db, id, sess, now, map[string]interface{}{
			"role":       "assistant",
			"providerID": "anthropic",
			"modelID":    "opus-4.1",
			"tokens":     map[string]interface{}{"input": in, "output": out},
			"finish":     "end_turn",
			"time":       map[string]interface{}{"created": now - 1000, "completed": now},
		})
	}
	// Distinct token counts so we can detect which sessions are filtered in.
	mk("m_exact", "s_exact", 100, 0)
	mk("m_desc", "s_desc", 200, 0)
	mk("m_sib", "s_sib", 400, 0) // ← must be excluded when scope=/repo/foo
	mk("m_other", "s_other", 800, 0)
}

// --- GetMetricsDashboard ---

func TestGetMetricsDashboard_DirFilter(t *testing.T) {
	db := openTestDB(t)
	defer db.Close()
	seedDirFilter(t, db)

	t.Run("empty dir matches everything (regression)", func(t *testing.T) {
		got, err := storedFixture(t, db).GetMetricsDashboard(t.Context(), MetricsDashboardOptions{
			RequestLimit: 50, SessionLimit: 50, ProjectLimit: 50,
		})

		if err != nil {
			t.Fatalf("GetMetricsDashboard: %v", err)
		}
		if got.Summary.Requests != 4 {
			t.Errorf("Requests = %d, want 4", got.Summary.Requests)
		}
		if got.Summary.InputTokens != 1500 {
			t.Errorf("InputTokens = %d, want 1500 (sum of all)", got.Summary.InputTokens)
		}
	})

	t.Run("dir scope includes self and descendants but not siblings", func(t *testing.T) {
		got, err := storedFixture(t, db).GetMetricsDashboard(t.Context(), MetricsDashboardOptions{
			RequestLimit: 50, SessionLimit: 50, ProjectLimit: 50,
			Dir: "/repo/foo",
		})

		if err != nil {
			t.Fatalf("GetMetricsDashboard: %v", err)
		}
		// Want: s_exact (100) + s_desc (200) = 300. Must EXCLUDE s_sib (400).
		if got.Summary.Requests != 2 {
			t.Errorf("Requests = %d, want 2 (exact + descendant only)", got.Summary.Requests)
		}
		if got.Summary.InputTokens != 300 {
			t.Errorf("InputTokens = %d, want 300; sibling /repo/foobar was incorrectly included", got.Summary.InputTokens)
		}
	})

	t.Run("dir scope filters the project log too", func(t *testing.T) {
		got, err := storedFixture(t, db).GetMetricsDashboard(t.Context(), MetricsDashboardOptions{
			RequestLimit: 50, SessionLimit: 50, ProjectLimit: 50,
			Dir: "/repo/foo",
		})

		if err != nil {
			t.Fatalf("GetMetricsDashboard: %v", err)
		}
		dirs := make(map[string]bool)
		for _, p := range got.Projects {
			dirs[p.Directory] = true
		}
		if !dirs["/repo/foo"] || !dirs["/repo/foo/sub"] {
			t.Errorf("project log missing expected dirs: %#v", dirs)
		}
		if dirs["/repo/foobar"] {
			t.Errorf("project log incorrectly included sibling /repo/foobar")
		}
	})

	t.Run("dir scope with no matches yields zero rows", func(t *testing.T) {
		got, err := storedFixture(t, db).GetMetricsDashboard(t.Context(), MetricsDashboardOptions{
			RequestLimit: 50, SessionLimit: 50, ProjectLimit: 50,
			Dir: "/nonexistent",
		})

		if err != nil {
			t.Fatalf("GetMetricsDashboard: %v", err)
		}
		if got.Summary.Requests != 0 {
			t.Errorf("Requests = %d, want 0", got.Summary.Requests)
		}
	})
}

// A path is not a LIKE pattern: "_" and "%" match only themselves, and case
// distinguishes directories.
func TestDirFilterMatchesPathLiterally(t *testing.T) {
	native := openTestDB(t)
	defer native.Close()
	now := time.Now().UnixMilli()
	for i, dir := range []string{
		"/repo/foo_bar", "/repo/foo_bar/sub", "/repo/foo-bar/sub", "/repo/FOO_BAR/sub",
		"/repo/a%b/sub", "/repo/a/x/b/sub", "/repo/caf\u00e9/sub",
	} {
		insertSession(t, native, dir, dir, dir, now, now)
		insertMessage(t, native, "m"+dir, dir, now, map[string]interface{}{
			"role": "assistant", "providerID": "p", "modelID": "m", "finish": "stop",
			"tokens": map[string]interface{}{"input": 1 << i},
		})
	}
	stored := storedFixture(t, native)
	for _, tc := range []struct {
		dir  string
		want int64
	}{
		{"/repo/foo_bar", 1<<0 | 1<<1},
		{"/repo/a%b", 1 << 4},
		{"/repo/caf\u00e9", 1 << 6},
	} {
		usage, err := stored.GetModelUsage(t.Context(), 0, tc.dir)
		if err != nil {
			t.Fatal(err)
		}
		var got int64
		for _, model := range usage {
			got += model.TokensIn
		}
		if got != tc.want {
			t.Errorf("GetModelUsage(%q) input tokens = %07b, want %07b", tc.dir, got, tc.want)
		}
	}
}

// --- GetDailyActivity ---

// --- GetModelUsage ---

// --- GetHourlyTokensByModel ---

// --- GetHourlyActivity ---

func TestDirectoryWhere(t *testing.T) {
	cases := []struct {
		name string
		dir  string
		want string
	}{
		{"empty dir produces empty fragment", "", ""},
		{"non-empty dir produces two-predicate fragment", "/repo/foo", "(s.directory = ? OR substr(s.directory, 1, length(?)) = ?)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			frag, args := directoryWhere(tc.dir)
			if frag != tc.want {
				t.Errorf("fragment = %q, want %q", frag, tc.want)
			}
			if tc.dir == "" {
				if len(args) != 0 {
					t.Errorf("args for empty dir = %#v, want empty", args)
				}
				return
			}
			if want := []interface{}{tc.dir, tc.dir + "/", tc.dir + "/"}; !slices.Equal(args, want) {
				t.Errorf("args = %v, want %v", args, want)
			}
		})
	}
}
