package asides

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/platforms"
)

// A run must be known before its row is visible: otherwise a quick Stop misses
// it, and the sweeper forgets a helper that is about to start.
func TestRunIsRegisteredBeforeItIsVisible(t *testing.T) {
	f := newFixture(t, answers("ok"))
	hold, err := f.db.SQL().BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan Result, 1)
	go func() {
		res, _ := f.module.Do(t.Context(), "claude", Request{Operation: Ask, Root: root, Question: "q"})
		done <- res
	}()
	registered := func() int {
		f.module.mu.Lock()
		defer f.module.mu.Unlock()
		return len(f.module.running)
	}
	for deadline := time.Now().Add(5 * time.Second); registered() == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the run was not registered before its row was written")
		}
	}
	if err := hold.Rollback(); err != nil {
		t.Fatal(err)
	}
	if res := <-done; res.Number != 1 {
		t.Fatalf("asked = %+v", res)
	}
	f.settled()
	if registered() != 0 {
		t.Fatal("a finished run stayed registered")
	}
}

func TestStoppedOrLateWhileWaitingNeverStarts(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		end        func(*fixture)
	}{
		{"stopped", stopped, func(f *fixture) { f.post("/1/stop", "", http.StatusOK) }},
		{"timed out", "too long", func(f *fixture) { time.Sleep(60 * time.Millisecond) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, answers("ok"))
			if tc.name == "timed out" {
				f.module.timeout = 50 * time.Millisecond
			}
			for range maxRunning {
				f.module.slots <- struct{}{}
			}
			f.post("", `{"question":"q"}`, http.StatusOK)
			tc.end(f)
			for range maxRunning {
				<-f.module.slots
			}
			if got := f.settled()[0].latest(); got.Status != Failed || !strings.Contains(got.Error, tc.want) {
				t.Fatalf("ended = %+v", got)
			}
			if asked := f.platform.requests(); len(asked) != 0 {
				t.Fatalf("the helper still ran: %+v", asked)
			}
		})
	}
}

func TestMachineRefusesMoreThanItCanHold(t *testing.T) {
	f := newFixture(t, hangs)
	ask := func(root string) Result {
		res, err := f.module.Do(t.Context(), "claude", Request{Operation: Ask, Root: root, Binding: root, Question: "q"})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	for i := range maxAdmitted {
		if res := ask(fmt.Sprint("root", i/maxPerRoot)); res.Refused != nil {
			t.Fatalf("question %d refused: %+v", i, res.Refused)
		}
	}
	if res := ask("other"); res.Refused == nil || res.Refused.Status != http.StatusTooManyRequests {
		t.Fatalf("admitted too many: %+v", res)
	}
	if left, err := f.module.store.list(t.Context(), "other", 10, 0); err != nil || len(left) != 0 {
		t.Fatalf("a refused question was stored: %+v, %v", left, err)
	}
	if res, _ := f.module.Do(t.Context(), "claude", Request{Operation: Stop, Root: "root0", Number: 1}); res.Refused != nil {
		t.Fatal(res.Refused)
	}
	for deadline := time.Now().Add(5 * time.Second); ask("other").Refused != nil; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("stopping one freed no room")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	f.module.mu.Lock()
	for _, stop := range f.module.running {
		stop()
	}
	f.module.mu.Unlock()
	f.module.Run(ctx)
}

func TestAnswerSurvivesAFailedCleanup(t *testing.T) {
	f := newFixture(t, func(context.Context, platforms.ToolFreeHelperRequest) (*platforms.ToolFreeHelperResult, error) {
		return &platforms.ToolFreeHelperResult{Text: "because"}, errors.Join(platforms.ErrHelperNotCleaned, errors.New("disk full"))
	})
	f.platform.cleanErr = errors.New("disk full")
	f.post("", `{"question":"why?"}`, http.StatusOK)
	if got := f.settled()[0].latest(); got.Status != Answered || got.Answer != "because" {
		t.Fatalf("answered = %+v", got)
	}
	if left, _ := f.module.store.helpers(t.Context()); len(left) != 1 {
		t.Fatalf("helpers kept for cleanup = %v", left)
	}
}

// A remote reply holds 4 MiB, so the list must stay below it however much
// text a conversation collected.
func TestListIsBoundedByBytes(t *testing.T) {
	f := newFixture(t, answers("ok"))
	add := func(number, id int) {
		if _, err := f.db.SQL().Exec(`INSERT OR IGNORE INTO aside(root,number,asked_at) VALUES(?,?,1)`, root, number); err != nil {
			t.Fatal(err)
		}
		if _, err := f.db.SQL().Exec(`INSERT INTO aside_exchange(root,number,id,question,answer,status,helper_id,asked_at) VALUES(?,?,?,'q',?,'answered','h',1)`,
			root, number, id, strings.Repeat("\x01", maxAnswerBytes)); err != nil {
			t.Fatal(err)
		}
	}
	add(1, 1)
	for id := range 40 {
		add(2, id+1)
	}
	add(3, 1)
	size := func(asides []Aside) int { data, _ := json.Marshal(asides); return len(data) }
	got := f.asides()
	if size(got) > 4<<20 || len(got) != 2 || got[1].Number != 3 {
		t.Fatalf("list has %d bytes in %d asides", size(got), len(got))
	}
	if ex := got[0].Exchanges; ex[len(ex)-1].ID != 40 || ex[0].ID <= 1 {
		t.Fatalf("kept exchanges %d to %d", ex[0].ID, ex[len(ex)-1].ID)
	}
	if got := f.post("/1/dismiss", "", http.StatusOK); got.Asides[0].Number != 1 || !got.Asides[0].Dismissed || size(got.Asides) > 4<<20 {
		t.Fatal("the aside an operation changed was dropped from its reply")
	}
}

func TestListKeepsWhatIsInUse(t *testing.T) {
	f := newFixture(t, answers("ok"))
	insert := func(number, id, at int, status Status, answer string) {
		t.Helper()
		for _, q := range []string{`INSERT OR IGNORE INTO aside(root,number,asked_at) VALUES(?1,?2,?4)`,
			`INSERT INTO aside_exchange(root,number,id,question,answer,status,helper_id,asked_at) VALUES(?1,?2,?3,'q',?6,?5,'h',?4)`} {
			if _, err := f.db.SQL().Exec(q, root, number, id, at, status, answer); err != nil {
				t.Fatal(err)
			}
		}
	}
	for n := 1; n <= maxListed+1; n++ {
		insert(n, 1, n, Answered, "a")
	}
	first := func() Aside { t.Helper(); return f.asides()[0] }
	if got := first(); got.Number != 2 {
		t.Fatalf("oldest listed = %d", got.Number)
	}
	// A reply makes an old aside recent again, while it runs and afterwards.
	insert(1, 2, 1000, Answering, "")
	if got := first(); got.Number != 1 || len(got.Exchanges) != 2 {
		t.Fatalf("replied aside is gone: %+v", got)
	}
	// Newer answers that fill the byte limit don't push out the running one.
	for n := range 10 {
		insert(300+n, 1, 2000+n, Answered, strings.Repeat("x", maxListBytes/5))
	}
	if got := first(); got.Number != 1 || got.latest().Status != Answering {
		t.Fatalf("running aside is gone: %+v", got)
	}
	if _, err := f.db.SQL().Exec(`DELETE FROM aside WHERE number>=300`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.SQL().Exec(`UPDATE aside_exchange SET status='answered',answer='late' WHERE status='answering'`); err != nil {
		t.Fatal(err)
	}
	if got := first(); got.Number != 1 || got.latest().Answer != "late" {
		t.Fatalf("answer to the reply is gone: %+v", got)
	}
}
