package server

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state/statetest"
)

type pushProbePlatform struct {
	*pushTestPlatform
	questions      []platforms.LivePrompt
	readLife       func(context.Context, string) (*platforms.SessionLifecycle, error)
	sidebarErr     error
	sidebarReads   atomic.Int64
	lifecycleReads atomic.Int64
}

func (p *pushProbePlatform) NotificationPrompts(context.Context, string) ([]platforms.LivePrompt, []platforms.LivePrompt, error) {
	return nil, p.questions, p.promptErr
}

func (p *pushProbePlatform) SidebarSessions(context.Context, platforms.SidebarQuery) ([]db.Session, error) {
	p.sidebarReads.Add(1)
	return slices.Clone(p.SessionList), p.sidebarErr
}

func (p *pushProbePlatform) SessionLifecycle(ctx context.Context, id string) (*platforms.SessionLifecycle, error) {
	p.lifecycleReads.Add(1)
	if p.readLife != nil {
		return p.readLife(ctx, id)
	}
	return p.pushTestPlatform.SessionLifecycle(ctx, id)
}

func newPushProbePlatform(owner string) *pushProbePlatform {
	return &pushProbePlatform{pushTestPlatform: &pushTestPlatform{
		fakePlatform: &fakePlatform{PlatformID: owner},
		life:         &platforms.SessionLifecycle{Status: db.StatusWaiting, LatestMessageRole: "assistant", LatestMessageID: "answer"},
	}}
}

func TestPushRelevantReadsCurrentOwnerAndEvent(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	p := newPushProbePlatform("r-owner:fake")
	other := newPushProbePlatform("r-other:fake")
	now := time.Now().UnixMilli()
	p.SessionList = []db.Session{
		{ID: "session", Status: db.StatusWaiting, TimeUpdated: now},
		{ID: "parent", Status: db.StatusBusy, PendingQuestion: true, TimeUpdated: now},
	}
	other.SessionList = p.SessionList[:1] // Same session ID on another owner.
	p.questions = []platforms.LivePrompt{{"id": "request:1", "sessionID": "child:2"}}
	reg.Register(p)
	reg.Register(other)
	const completion = "ocman:r-owner:fake:session:completed:answer"
	const prompt = "ocman:r-owner:fake:parent:child:2:request:1"
	due := map[string]bool{completion: true, prompt: true, "ocman:r-owner:fake:parent:child:2:other": true}
	if rows, err := s.pushSnapshot(t.Context()); err != nil || len(rows) != 3 {
		t.Fatalf("discovery = %v, %v", rows, err)
	}
	if relevant, err := s.pushRelevant(t.Context(), due); err != nil || len(relevant) != 2 || !relevant[completion] || !relevant[prompt] {
		t.Fatalf("due relevance = %v, %v", relevant, err)
	}
	if other.lifecycleReads.Load() != 1 || p.lifecycleReads.Load() != 2 {
		t.Fatal("send-time read checked a completion on a different owner or reused discovery")
	}
	p.life.Status = db.StatusBusy // Sidebar can still show the old terminal status.
	p.questions = nil             // The child question resolved after discovery.
	if relevant, err := s.pushRelevant(t.Context(), due); err != nil || len(relevant) != 0 {
		t.Fatalf("resumed or resolved event still relevant: %v, %v", relevant, err)
	}
	p.life.Status = db.StatusWaiting
	if err := s.stateDB.MarkSessionSeen(t.Context(), string(p.ID()), "session", now); err != nil {
		t.Fatal(err)
	}
	if relevant, err := s.pushRelevant(t.Context(), due); err != nil || len(relevant) != 0 {
		t.Fatalf("seen event still relevant: %v, %v", relevant, err)
	}

	readErr := errors.New("owner read failed")
	other.sidebarErr = readErr
	if _, err := s.pushRelevant(t.Context(), due); !errors.Is(err, readErr) {
		t.Fatalf("strict sidebar failure swallowed: %v", err)
	}
	other.sidebarErr = nil
	p.SessionList[0].TimeUpdated++ // An unread turn after the seen write.
	p.lifeErr = readErr
	if _, err := s.pushRelevant(t.Context(), due); !errors.Is(err, readErr) {
		t.Fatalf("due lifecycle failure swallowed: %v", err)
	}
	if relevant, err := s.pushRelevant(t.Context(), nil); err != nil || len(relevant) != 0 {
		t.Fatalf("empty due list = %v, %v", relevant, err)
	}
}

// Measure the read phase only, with a fake owner backed by a disposable
// SQLite fixture for lifecycle probes. No workers, RPCs or push sends run.
func BenchmarkPushReads(b *testing.B) {
	for _, scenario := range []struct {
		name               string
		discovery, overlap bool
		due                int
	}{
		{name: "subscriber-idle", discovery: true},
		{name: "ordinary", discovery: true, due: 1},
		{name: "concurrent", discovery: true, overlap: true, due: 8},
		{name: "retry", due: 1},
	} {
		for _, narrowed := range []bool{false, true} {
			mode := "full"
			if narrowed {
				mode = "due-only"
			}
			b.Run(scenario.name+"/"+mode, func(b *testing.B) {
				st := statetest.Open(b, ModuleSchemas()...)
				reg := platforms.NewRegistry()
				s := New(nil, st, "127.0.0.1:0", reg, nil)
				p := newPushProbePlatform("r-owner:fake")
				reg.Register(p)
				if _, err := st.SQL().Exec(`CREATE TABLE bench_lifecycle (id TEXT PRIMARY KEY, message TEXT NOT NULL)`); err != nil {
					b.Fatal(err)
				}
				p.readLife = func(ctx context.Context, id string) (*platforms.SessionLifecycle, error) {
					life := *p.life
					err := st.SQL().QueryRowContext(ctx, `SELECT message FROM bench_lifecycle WHERE id=?`, id).Scan(&life.LatestMessageID)
					return &life, err
				}
				now := time.Now().UnixMilli()
				due := make(map[string]bool)
				for i := range 200 {
					id := fmt.Sprintf("session-%03d", i)
					status := db.StatusBusy
					if i < 80 {
						status = db.StatusWaiting
						if _, err := st.SQL().Exec(`INSERT INTO bench_lifecycle VALUES (?, 'answer')`, id); err != nil {
							b.Fatal(err)
						}
					}
					p.SessionList = append(p.SessionList, db.Session{ID: id, Status: status, TimeUpdated: now})
					if i < scenario.due {
						due["ocman:r-owner:fake:"+id+":completed:answer"] = true
					}
				}
				discover := func() error {
					_, err := s.pushSnapshot(b.Context())
					return err
				}
				recheck := func() error {
					if narrowed {
						_, err := s.pushRelevant(b.Context(), due)
						return err
					}
					rows, err := s.pushSnapshot(b.Context())
					keys := make(map[string]bool, len(rows))
					for _, row := range rows {
						keys[row.Key] = true
					}
					return err
				}
				b.ReportAllocs()
				for b.Loop() {
					if scenario.overlap {
						result := make(chan error, 1)
						go func() { result <- discover() }()
						if err := errors.Join(recheck(), <-result); err != nil {
							b.Fatal(err)
						}
						continue
					}
					if scenario.discovery {
						if err := discover(); err != nil {
							b.Fatal(err)
						}
					}
					if len(due) > 0 {
						if err := recheck(); err != nil {
							b.Fatal(err)
						}
					}
				}
				b.ReportMetric(float64(p.sidebarReads.Load())/float64(b.N), "sidebar/op")
				b.ReportMetric(float64(p.lifecycleReads.Load())/float64(b.N), "lifecycle/op")
			})
		}
	}
}
