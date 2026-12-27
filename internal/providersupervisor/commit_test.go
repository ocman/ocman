package providersupervisor

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/providerprotocol"
)

func event(kind, props string) providerprotocol.Event {
	return providerprotocol.Event{Type: kind, Properties: json.RawMessage(props)}
}

// stream reads n sequence ids from an attached /events stream, then
// disconnects. It returns errors so that it can run outside the test goroutine.
func stream(ctx context.Context, server *httptest.Server, query string, n int) ([]uint64, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/events?"+query, nil)
	if err != nil {
		return nil, err
	}
	resp, err := server.Client().Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	var ids []uint64
	for scanner := bufio.NewScanner(resp.Body); len(ids) < n; {
		if !scanner.Scan() {
			return ids, fmt.Errorf("stream ended after %d of %d events: %w", len(ids), n, cmp.Or(scanner.Err(), io.EOF))
		}
		if value, ok := strings.CutPrefix(scanner.Text(), "id: "); ok {
			id, err := strconv.ParseUint(value, 10, 64)
			if err != nil {
				return ids, err
			}
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func sequences(from, to uint64) []uint64 {
	var out []uint64
	for seq := from; seq <= to; seq++ {
		out = append(out, seq)
	}
	return out
}

// Publishers of several sessions, snapshots and streams run concurrently.
// Callbacks run in sequence order, each session keeps its publisher's order,
// and an unscoped stream sees every sequence once and in order, also across a
// reconnect from its last cursor. A snapshot's cursor covers exactly the events
// its state includes.
func TestConcurrentPublishersKeepOneOrder(t *testing.T) {
	const sessions, each = 4, 200
	s := supervisor(t)
	server := httptest.NewServer(s)
	defer server.Close()
	type result struct {
		ids []uint64
		err error
	}
	first := make(chan result, 1)
	go func() {
		ids, err := stream(t.Context(), server, "after=0", sessions*each/2)
		first <- result{ids, err}
	}()

	var applied []uint64       // guarded by s.mu: callbacks run under it
	counts := map[string]int{} // guarded by s.mu: events applied per session
	s.backend.Snapshot = func(_ context.Context, id string) ([]providerprotocol.Event, error) {
		return []providerprotocol.Event{event("count", strconv.Itoa(counts[id]))}, nil
	}
	var snapshots [sessions][]providerprotocol.Snapshot
	var wg sync.WaitGroup
	for i := range sessions {
		id := fmt.Sprint("s", i)
		wg.Go(func() {
			for j := range each {
				props := fmt.Sprintf(`{"part":{"sessionID":"s%d","id":"p%d"}}`, i, j)
				if err := s.Publish(event("message.part.updated", props), func() { applied = append(applied, s.seq); counts[id]++ }); err != nil {
					t.Error(err)
				}
			}
		})
		wg.Go(func() {
			for range 20 {
				var snap providerprotocol.Snapshot
				w := request(s, "GET", "/sessions/"+id+"/snapshot", "")
				if err := json.Unmarshal(w.Body.Bytes(), &snap); err != nil || w.Code != http.StatusOK || snap.Lease == "" || len(snap.Events) != 1 {
					t.Errorf("snapshot: status %d, %+v, %v", w.Code, snap, err)
					return
				}
				snapshots[i] = append(snapshots[i], snap)
			}
		})
	}
	wg.Wait()

	if want := sequences(1, sessions*each); !slices.Equal(applied, want) {
		t.Fatalf("callbacks ran out of sequence order: %v", applied)
	}
	for i := range sessions {
		records := s.sessions[fmt.Sprint("s", i)].records
		if len(records) != each {
			t.Fatalf("session s%d retained %d records, want %d", i, len(records), each)
		}
		for j, rec := range records {
			if !strings.Contains(string(rec.Event.Properties), fmt.Sprintf(`"p%d"`, j)) {
				t.Fatalf("session s%d record %d = %s", i, j, rec.Event.Properties)
			}
		}
		for _, snap := range snapshots[i] {
			covered := 0
			for _, rec := range records {
				if rec.Sequence <= snap.Cursor {
					covered++
				}
			}
			if state := string(snap.Events[0].Properties); state != strconv.Itoa(covered) {
				t.Fatalf("session s%d snapshot at %d includes %s events, want %d", i, snap.Cursor, state, covered)
			}
		}
	}
	var got []uint64
	select {
	case res := <-first:
		if res.err != nil {
			t.Fatal(res.err)
		}
		got = res.ids
	case <-time.After(20 * time.Second):
		t.Fatal("the first stream never reported")
	}
	rest, err := stream(t.Context(), server, fmt.Sprint("after=", got[len(got)-1]), sessions*each/2)
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, rest...)
	if !slices.Equal(got, sequences(1, sessions*each)) {
		t.Fatalf("streamed sequences %v", got)
	}
}

// PublishIf checks its condition and publishes as one step: a turn begun
// concurrently is either refused the idle edge or begins after it.
func TestPublishIfIsAtomicWithBeginTurn(t *testing.T) {
	for range 200 {
		s := supervisor(t)
		turn := 1 // guarded by s.mu: callbacks run under it
		if err := s.BeginTurn("s", nil); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		wg.Go(func() {
			if err := s.BeginTurn("s", func() { turn = 2 }); err != nil {
				t.Error(err)
			}
		})
		wg.Go(func() {
			_, err := s.PublishIf(func() bool { return turn == 1 }, func(providerprotocol.Event) {},
				event("session.status", `{"sessionID":"s","status":{"type":"error"}}`), event("session.idle", `{"sessionID":"s"}`))
			if err != nil {
				t.Error(err)
			}
		})
		wg.Wait()
		if !s.Active("s") {
			t.Fatal("a stale idle edge followed the next turn's start")
		}
	}
}

// An event that is refused takes no sequence and runs no callback, and
// PublishIf stops there.
func TestRefusedEventExposesNothing(t *testing.T) {
	s := supervisor(t)
	refused := event("message.part.delta", `{"sessionID":"s","delta":"`+strings.Repeat("a", providerprotocol.MaxEventBytes)+`"}`)
	if err := s.Publish(refused, func() { t.Error("applied a refused event") }); err == nil {
		t.Fatal("accepted an oversized event")
	}
	var applied []string
	ok, err := s.PublishIf(nil, func(e providerprotocol.Event) { applied = append(applied, e.Type) },
		event("session.status", `{"sessionID":"s","status":{"type":"error"}}`), refused, event("session.idle", `{"sessionID":"s"}`))
	if !ok || err == nil || !slices.Equal(applied, []string{"session.status"}) {
		t.Fatalf("PublishIf = %v %v, applied %v", ok, err, applied)
	}
	if n := len(s.sessions["s"].records); n != 1 || s.seq != 1 {
		t.Fatalf("records %d, sequence %d; want 1 and 1", n, s.seq)
	}
}

// The largest accepted event still fits the line length consumers scan with.
func TestLargestEventFitsAStreamLine(t *testing.T) {
	s := supervisor(t)
	const wrap = `{"sessionID":"s","delta":""}`
	overhead := len(`{"type":"message.part.delta","properties":}`) + len(wrap)
	fits := providerprotocol.MaxEventBytes - framingOverhead - overhead
	props := func(n int) string { return `{"sessionID":"s","delta":"` + strings.Repeat("a", n) + `"}` }
	if err := s.Publish(event("message.part.delta", props(fits+1)), nil); err == nil {
		t.Fatal("accepted an event over the limit")
	}
	if err := s.Publish(event("message.part.delta", props(fits)), nil); err != nil {
		t.Fatal(err)
	}
	scanner := bufio.NewScanner(strings.NewReader(replayed(t, s)))
	scanner.Buffer(make([]byte, 4096), providerprotocol.MaxEventBytes)
	for scanner.Scan() {
		if strings.HasPrefix(scanner.Text(), "data: ") {
			return
		}
	}
	t.Fatalf("a consumer cannot read the largest event: %v", scanner.Err())
}

// A headless reconnect re-delivers unanswered prompts under new sequences and
// no resolved one.
func TestHeadlessReplaySkipsResolvedPrompt(t *testing.T) {
	s := supervisor(t)
	publish(t, s, "permission.asked", `{"sessionID":"s","id":"open"}`)
	publish(t, s, "permission.asked", `{"sessionID":"s","id":"resolved"}`)
	publish(t, s, "permission.replied", `{"sessionID":"s","requestID":"resolved","reply":"once"}`)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/events?consumer=headless&after=3", nil).WithContext(ctx))
	if body := w.Body.String(); !strings.Contains(body, "id: 4\n") || strings.Contains(body, "id: 5\n") || !strings.Contains(body, `"open"`) || strings.Contains(body, `"resolved"`) {
		t.Fatalf("replay = %s", body)
	}
}

// replayed returns what a stream attached from the start is sent.
func replayed(t *testing.T, s *Supervisor) string {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	cancel() // the handler writes the retained batch before it waits
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/events", nil).WithContext(ctx))
	return w.Body.String()
}
