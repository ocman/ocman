package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/prworkflow"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/testutil"
)

// connectedMachine is a named connection of the machine "online".
type connectedMachine struct{ canonicalFake }

func (connectedMachine) CanonicalSources() (string, string, []string) {
	return "online", "opencode", []string{"src"}
}

// prPlatformCases returns a session for every way its platform is resolved.
func prPlatformCases(t *testing.T) (*Server, map[string]string) {
	t.Helper()
	s, local := namedConnectionServer(t)
	catalogue, err := sessioncatalog.New(s.stateDB)
	if err != nil {
		t.Fatal(err)
	}
	native := func(source string) string {
		t.Helper()
		from := sessioncatalog.Source{OwnerID: "owner", Platform: "test", SourceKey: source}
		if _, err := catalogue.Reconcile(t.Context(), from, []sessioncatalog.NativeSession{{ID: "in-" + source, Directory: "/repo"}}); err != nil {
			t.Fatal(err)
		}
		row, err := catalogue.FindBinding(t.Context(), sessioncatalog.Binding{OwnerID: "owner", Platform: "test", SourceKey: source, NativeID: "in-" + source})
		if err != nil {
			t.Fatal(err)
		}
		return row.ID
	}
	mirror := func(n int, owner string) string {
		t.Helper()
		id := fmt.Sprintf("ocm_%08d-2222-4222-8222-222222222222", n)
		if err := catalogue.MirrorCanonical(t.Context(), sessioncatalog.Session{ID: id, OwnerID: owner, Platform: "opencode", SourceKey: "src", Origin: sessioncatalog.User, CreationState: sessioncatalog.Ready}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	remote := connectedMachine{canonicalFake{&fakePlatform{PlatformID: "opencode"}}}
	if err := s.registry.RegisterConnection("r-online:cnx_remote", remote); err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{
		"local":                local,
		"source without route": native("unrecorded"),
		"unreachable source":   native("disabled"),
		"disconnected machine": mirror(1, "box"),
		"connected machine":    mirror(2, "online"),
		"missing":              "ocm_33333333-3333-4333-8333-333333333333",
		"not canonical":        "native",
		"empty":                "",
		"switched":             native("switched"),
		"active execution":     native("active"),
		"retired execution":    native("retired"),
	}
	// Last, because discovery waits for an unfinished creation.
	unfinished, _, err := catalogue.Reserve(t.Context(), sessioncatalog.Reservation{OwnerID: "owner", Platform: "test", RequestKey: "unfinished", PayloadHash: strings.Repeat("ab", 32), Directory: "/repo", Origin: sessioncatalog.User})
	if err != nil {
		t.Fatal(err)
	}
	cases["unfinished"] = unfinished.ID
	if _, err := s.stateDB.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count) VALUES
		(?1,0,?1,'cnx_work',0,1),(?1,1,?2,'cnx_retired',1,2),(?1,2,?3,'cnx_active',2,NULL)`, cases["switched"], cases["retired execution"], cases["active execution"]); err != nil {
		t.Fatal(err)
	}
	s.registry.SetSourceResolver(func(_ context.Context, owner, kind, source string) (platforms.ID, error) {
		switch {
		case owner != "owner":
			return "", platforms.ErrPlatformUnreachable
		case kind == "test" && source == "source":
			return "cnx_work", nil
		case kind == "test" && source == "disabled":
			return "cnx_disabled", nil
		}
		return "", platforms.ErrNotFound
	})
	return s, cases
}

// A batch must answer exactly as a single lookup does for every session.
func TestPRPlatformsMatchesPRPlatform(t *testing.T) {
	s, cases := prPlatformCases(t)
	check := func(t *testing.T, want map[string]string) {
		t.Helper()
		var ids []string
		for _, id := range cases {
			ids = append(ids, id, id)
		}
		batch, err := s.prPlatforms(t.Context(), ids)
		if err != nil {
			t.Fatal(err)
		}
		for name, id := range cases {
			single, err := s.prPlatform(t.Context(), id)
			if err != nil {
				t.Fatal(err)
			}
			if batch[id] != single {
				t.Errorf("%s: batch %q, single %q", name, batch[id], single)
			}
			if platform, ok := want[name]; ok && single != platform {
				t.Errorf("%s = %q, want %q", name, single, platform)
			}
		}
	}
	t.Run("canonical", func(t *testing.T) {
		check(t, map[string]string{"local": "cnx_work", "disconnected machine": "r-box:opencode", "connected machine": "r-online:cnx_remote",
			"switched": "cnx_active", "active execution": "cnx_active", "retired execution": "cnx_active", "missing": "", "source without route": "", "unreachable source": ""})
	})
	t.Run("seam", func(t *testing.T) {
		s.canonicalRow = func(_ context.Context, id string) (sessioncatalog.Session, error) {
			if id == cases["missing"] {
				return sessioncatalog.Session{}, sessioncatalog.ErrNotFound
			}
			return sessioncatalog.Session{ID: id, OwnerID: "box", Platform: "test", SourceKey: "source"}, nil
		}
		defer func() { s.canonicalRow = nil }()
		check(t, map[string]string{"local": "r-box:test", "missing": ""})
	})
	if got, err := s.prPlatforms(t.Context(), nil); err != nil || len(got) != 0 {
		t.Fatalf("no sessions: %v %v", got, err)
	}
}

// Without canonical identities only the adapters know their sessions.
func TestPRPlatformsWithoutCanonicalIdentities(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	for _, platform := range []string{"fake-a", "fake-b"} {
		reg.Register(&fakePlatform{PlatformID: platform, SessionList: []db.Session{{ID: platform + "-1"}}})
	}
	ids := []string{"fake-a-1", "fake-b-1", "unknown"}
	for _, without := range []string{"identities", "catalogue"} {
		got, err := s.prPlatforms(t.Context(), ids)
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range ids {
			if want, err := s.prPlatform(t.Context(), id); err != nil || got[id] != want {
				t.Errorf("without %s, %s: batch %q, single %q %v", without, id, got[id], want, err)
			}
		}
		if got["fake-b-1"] != "fake-b" {
			t.Errorf("without %s: %v", without, got)
		}
		s.canonicalRow = func(context.Context, string) (sessioncatalog.Session, error) {
			return sessioncatalog.Session{}, sessioncatalog.ErrInvalid
		}
	}
}

// One session that cannot be resolved fails the batch: leaving it out would
// show its PR as unlinked.
func TestPRPlatformsReportsFailedLookups(t *testing.T) {
	unreadable := errors.New("unreadable")
	for name, tc := range map[string]struct {
		fail func(*testing.T, *Server)
		want error
	}{
		"connections": {func(_ *testing.T, s *Server) {
			s.registry.SetSourceResolver(func(context.Context, string, string, string) (platforms.ID, error) { return "", unreadable })
		}, unreadable},
		"identity": {func(_ *testing.T, s *Server) {
			s.canonicalRow = func(context.Context, string) (sessioncatalog.Session, error) {
				return sessioncatalog.Session{}, unreadable
			}
		}, unreadable},
		"switches": {func(t *testing.T, s *Server) {
			if _, err := s.stateDB.SQL().Exec(`ALTER TABLE session_segment RENAME TO gone`); err != nil {
				t.Fatal(err)
			}
		}, nil},
		"catalogue": {func(t *testing.T, s *Server) {
			if _, err := s.stateDB.SQL().Exec(`ALTER TABLE session_remote_metadata RENAME TO gone`); err != nil {
				t.Fatal(err)
			}
		}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			s, cases := prPlatformCases(t)
			tc.fail(t, s)
			if got, err := s.prPlatforms(t.Context(), []string{cases["source without route"]}); err == nil || got != nil || tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("batch = %v, %v", got, err)
			}
		})
	}
}

// linkedRepoServer links PRs of one repository to sessions spread evenly over
// named local connections. Every PR gets perPR sessions.
func linkedRepoServer(t testing.TB, connections, prs, perPR, unrelated, payloadBytes int) *Server {
	t.Helper()
	s, reg := newSessionsTestServer(t)
	s.historyOwner = "owner"
	catalogue, err := sessioncatalog.New(s.stateDB)
	if err != nil {
		t.Fatal(err)
	}
	links := prs*perPR + unrelated
	var ids []string
	for c := range connections {
		source := fmt.Sprintf("source-%d", c)
		p := &connectionEventPlatform{compactEventPlatform: &compactEventPlatform{fakePlatform: &fakePlatform{PlatformID: "claudecode"}}, owner: "owner", source: source}
		if err := reg.RegisterConnection(platforms.ID(fmt.Sprintf("cnx_%d", c)), p); err != nil {
			t.Fatal(err)
		}
		var native []sessioncatalog.NativeSession
		for i := c; i < links; i += connections {
			native = append(native, sessioncatalog.NativeSession{ID: fmt.Sprintf("native-%d", i), Directory: "/repo"})
		}
		if _, err := catalogue.Reconcile(t.Context(), sessioncatalog.Source{OwnerID: "owner", Platform: "claudecode", SourceKey: source}, native); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := s.stateDB.SQL().Query(`SELECT id FROM session_catalog ORDER BY CAST(substr(native_id,8) AS INTEGER)`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil || len(ids) != links {
		t.Fatalf("seeded %d sessions, want %d: %v", len(ids), links, err)
	}
	tx, err := s.stateDB.SQL().Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	for i, id := range ids {
		l := prworkflow.Link{SessionID: id, Directory: "/repo", RemoteID: "local", Number: i/perPR + 1, Remote: forge.Remote{Host: "github.com", Repo: "team/repo"},
			PR: forge.PR{Status: "merged", Body: strings.Repeat("x", payloadBytes)}}
		if i >= prs*perPR {
			l.Number, l.Remote.Repo = i, fmt.Sprintf("team/other-%d", i%50)
		}
		payload, err := json.Marshal(l)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(`INSERT INTO session_pull_request VALUES(?,?,?,?,?)`, id, l.Remote.Host, l.Remote.Repo, l.Number, string(payload)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return s
}

func pageNumbers(n int) []int {
	numbers := make([]int, n)
	for i := range numbers {
		numbers[i] = i + 1
	}
	return numbers
}

// The PR list must not query per link or per connection.
func TestPRLinkedSessionsStatementsDoNotGrow(t *testing.T) {
	exporter := testutil.RecordSQL(t)
	statements := func(connections, prs int) []string {
		t.Helper()
		s := linkedRepoServer(t, connections, prs, 2, 3, 0)
		exporter.Reset()
		got, err := s.prLinkedSessions(t.Context(), "local", "github.com", "team/repo", pageNumbers(prs))
		if err != nil || len(got) != prs || len(got[1]) != 2 {
			t.Fatalf("%d connections, %d PRs: %d linked, first %+v, %v", connections, prs, len(got), got[1], err)
		}
		var out []string
		for _, span := range exporter.GetSpans() {
			if span.Name != "sql.conn.query" {
				continue
			}
			for _, attr := range span.Attributes {
				if attr.Key == "db.query.summary" {
					out = append(out, attr.Value.AsString())
				}
			}
		}
		return out
	}
	few, many := statements(2, 2), statements(8, 40)
	slices.Sort(few)
	slices.Sort(many)
	if len(few) == 0 || len(few) > 5 || !slices.Equal(few, many) {
		t.Fatalf("2 connections with 4 links used %d statements, 8 with 80 links used %d:\n%s", len(few), len(many), strings.Join(few, "\n"))
	}
}

// Only the PRs on the page are resolved: an unreadable session elsewhere in
// the repository costs nothing.
func TestPRLinkedSessionsReadsOnlyThePage(t *testing.T) {
	s := linkedRepoServer(t, 2, 4, 2, 1, 0)
	got, err := s.prLinkedSessions(t.Context(), "local", "github.com", "team/repo", []int{2, 4, 99})
	if err != nil || len(got) != 2 || len(got[2]) != 2 || len(got[4]) != 2 {
		t.Fatalf("page = %+v, %v", got, err)
	}
	// A session that cannot be read fails only the pages that show its PR.
	var offPage string
	if err := s.stateDB.SQL().QueryRow(`SELECT session_id FROM session_pull_request WHERE repo='team/repo' AND number=3 LIMIT 1`).Scan(&offPage); err != nil {
		t.Fatal(err)
	}
	s.canonicalRow = func(ctx context.Context, id string) (sessioncatalog.Session, error) {
		if id == offPage {
			return sessioncatalog.Session{}, errors.New("unreadable")
		}
		catalogue, err := sessioncatalog.New(s.stateDB)
		if err != nil {
			return sessioncatalog.Session{}, err
		}
		return catalogue.GetCanonical(ctx, id)
	}
	if got, err := s.prLinkedSessions(t.Context(), "local", "github.com", "team/repo", []int{2, 4}); err != nil || len(got) != 2 {
		t.Errorf("unreadable session off the page: %+v, %v", got, err)
	}
	if _, err := s.prLinkedSessions(t.Context(), "local", "github.com", "team/repo", []int{2, 3}); err == nil {
		t.Error("unreadable session on the page was ignored")
	}
	if got, err := s.prLinkedSessions(t.Context(), "local", "github.com", "team/repo", []int{}); err != nil || len(got) != 0 {
		t.Fatalf("empty page = %+v, %v", got, err)
	}
}

// The shape of a heavily used database: 9,000 links of 2.8 KB, 3,200 of them
// in the listed repository, on 8 connections, and a page of 30 PRs.
func BenchmarkPRLinkedSessions(b *testing.B) {
	s := linkedRepoServer(b, 8, 1600, 2, 5800, 2800)
	page := pageNumbers(30)
	b.ReportAllocs()
	for b.Loop() {
		if got, err := s.prLinkedSessions(b.Context(), "local", "github.com", "team/repo", page); err != nil || len(got) < len(page) {
			b.Fatal(len(got), err)
		}
	}
}
