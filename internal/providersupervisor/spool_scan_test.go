package providersupervisor

import (
	"fmt"
	"math"
	"math/rand/v2"
	"net/http"
	"slices"
	"testing"
	"time"
)

func recordSequences(records []record) []uint64 {
	out := []uint64{}
	for _, rec := range records {
		out = append(out, rec.Sequence)
	}
	return out
}

func TestSpoolSince(t *testing.T) {
	// Sequences are supervisor-wide, so one session's have gaps.
	p := &sessionSpool{records: []record{{Sequence: 3}, {Sequence: 4}, {Sequence: 9}}}
	for _, tc := range []struct {
		after uint64
		want  []uint64
	}{
		{0, []uint64{3, 4, 9}},
		{2, []uint64{3, 4, 9}},
		{3, []uint64{4, 9}},
		{4, []uint64{9}},
		{6, []uint64{9}},
		{8, []uint64{9}},
		{9, []uint64{}},
		{math.MaxUint64, []uint64{}},
	} {
		if got := recordSequences(p.since(tc.after)); !slices.Equal(got, tc.want) {
			t.Errorf("since(%d) = %v, want %v", tc.after, got, tc.want)
		}
	}
	if got := (&sessionSpool{}).since(0); len(got) != 0 {
		t.Errorf("empty spool returned %v", got)
	}
}

func TestPruneCut(t *testing.T) {
	asked := event("permission.asked", `{"sessionID":"s","id":"p"}`)
	replied := event("permission.replied", `{"sessionID":"s","requestID":"p"}`)
	plain := event("message.part.updated", `{"part":{"sessionID":"s","id":"x"}}`)
	turn := []record{{Sequence: 2, Event: plain}, {Sequence: 3, Event: asked}, {Sequence: 5, Event: plain}, {Sequence: 7, Event: replied}}
	for _, tc := range []struct {
		name         string
		records      []record
		ack, minimum uint64
		pending      bool
		want         int
	}{
		{"no records", nil, 5, 9, false, 0},
		{"never acknowledged", turn, 0, 9, false, 0},
		{"head after ack", turn, 1, 9, false, 0},
		{"head is ack", turn, 2, 9, false, 1},
		{"late resolution keeps its ask", turn, 5, 9, false, 1},
		{"resolution acknowledged too", turn, 7, 9, false, 4},
		{"lease behind ack", turn, 5, 4, false, 0},
		{"pending prompt", turn, 7, 9, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &sessionSpool{records: tc.records, ack: tc.ack, pending: map[string]record{}}
			if tc.pending {
				p.pending["q"] = record{}
			}
			if got := pruneCut(p, tc.minimum); got != tc.want {
				t.Fatalf("cut %d, want %d", got, tc.want)
			}
		})
	}
}

// scanSince and scanPruneCut are the plain full scans that since and pruneCut
// must agree with.
func scanSince(p *sessionSpool, sequence uint64) []record {
	var out []record
	for _, rec := range p.records {
		if rec.Sequence > sequence {
			out = append(out, rec)
		}
	}
	return out
}

func scanPruneCut(p *sessionSpool, minimum uint64) int {
	if p.ack == 0 || p.ack > minimum || len(p.pending) != 0 {
		return 0
	}
	late := map[string]bool{}
	for _, rec := range p.records {
		if id := resolvedID(rec.Event); rec.Sequence > p.ack && id != "" {
			late[id] = true
		}
	}
	cut := 0
	for cut < len(p.records) && p.records[cut].Sequence <= p.ack && !late[askedID(p.records[cut].Event)] {
		cut++
	}
	return cut
}

// Random turns, prompts, acknowledgments and leases over several sessions keep
// spools sorted, and the shortcuts equal to full scans.
func TestSpoolShortcutsMatchFullScans(t *testing.T) {
	old := retainLimit
	retainLimit = 12
	defer func() { retainLimit = old }()
	pruned, late := 0, 0
	for seed := range uint64(20) {
		rng := rand.New(rand.NewPCG(seed, 1))
		s := supervisor(t)
		prompts := map[string][]string{}
		for step := range 400 {
			id := fmt.Sprint("s", rng.IntN(3))
			switch rng.IntN(8) {
			case 0:
				prompt := fmt.Sprint("p", step)
				publish(t, s, "permission.asked", fmt.Sprintf(`{"sessionID":%q,"id":%q}`, id, prompt))
				prompts[id] = append(prompts[id], prompt)
			case 1, 2:
				if open := prompts[id]; len(open) != 0 {
					publish(t, s, "permission.replied", fmt.Sprintf(`{"sessionID":%q,"requestID":%q}`, id, open[0]))
					prompts[id] = open[1:]
				}
			case 3:
				publish(t, s, "session.idle", fmt.Sprintf(`{"sessionID":%q}`, id))
				if w := request(s, "POST", "/sessions/"+id+"/ack", fmt.Sprintf(`{"sequence":%d}`, s.seq)); w.Code != http.StatusNoContent {
					t.Fatal(w.Code, w.Body.String())
				}
			case 4:
				s.mu.Lock()
				if _, err := s.newScopedLease(s.seq, time.Now().Add(time.Hour), id); err != nil {
					t.Fatal(err)
				}
				s.mu.Unlock()
			case 5:
				s.mu.Lock()
				for lease := range s.leases {
					delete(s.leases, lease)
					break
				}
				s.mu.Unlock()
			default:
				publish(t, s, "message.part.updated", fmt.Sprintf(`{"part":{"sessionID":%q,"id":"x"}}`, id))
			}
			s.mu.Lock()
			for id, p := range s.sessions {
				got := recordSequences(p.records)
				if !slices.IsSorted(got) || len(slices.Compact(slices.Clone(got))) != len(got) {
					t.Fatalf("seed %d step %d: %s is not strictly ascending: %v", seed, step, id, got)
				}
				for _, cursor := range []uint64{0, p.ack, s.floor(id), rng.Uint64N(s.seq + 2)} {
					if got, want := recordSequences(p.since(cursor)), recordSequences(scanSince(p, cursor)); !slices.Equal(got, want) {
						t.Fatalf("seed %d step %d: since(%d) = %v, want %v", seed, step, cursor, got, want)
					}
					got, want := pruneCut(p, cursor), scanPruneCut(p, cursor)
					if got != want {
						t.Fatalf("seed %d step %d: pruneCut(%d) = %d, want %d", seed, step, cursor, got, want)
					}
					if want > 0 {
						pruned++
					}
				}
				if len(p.records) != 0 && p.records[0].Sequence <= p.ack && len(p.pending) == 0 {
					late++
				}
			}
			if rng.IntN(3) == 0 {
				s.prune()
			}
			s.mu.Unlock()
		}
	}
	if pruned == 0 || late == 0 {
		t.Fatalf("walk covered %d prunable and %d retained heads", pruned, late)
	}
}
