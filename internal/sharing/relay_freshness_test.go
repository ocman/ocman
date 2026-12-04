package sharing

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/platformtest"
	"github.com/ocman/ocman/internal/relay"
	"github.com/ocman/ocman/internal/share"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
)

func addLargeTurn(a *delayedHistoryAdapter) string {
	answer := a.addTurn()
	for i := range 12 {
		a.detail.Parts = append(a.detail.Parts, db.Part{ID: fmt.Sprintf("%s-%d", answer, i), MessageID: answer, Data: json.RawMessage(fmt.Sprintf(`{"type":"text","text":%q}`, strings.Repeat("a", 5000)))})
	}
	return answer
}

func publishedMessages(t *testing.T, link state.ShareLink) map[string]bool {
	t.Helper()
	seen := map[string]bool{}
	for _, chunk := range publishedChunks(t, link) {
		for _, msg := range chunk.Messages {
			seen[msg.ID] = true
		}
	}
	return seen
}

func publishedChunks(t *testing.T, link state.ShareLink) []relayChunk {
	t.Helper()
	resp, err := http.Get(link.RelayURL + "/s/" + link.RelayID + "?from=0")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body struct {
		Chunks []struct {
			Seq  uint64 `json:"seq"`
			Data string `json:"data"`
		} `json:"chunks"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	key, err := share.ParseKey(link.RelayKey)
	if err != nil {
		t.Fatal(err)
	}
	var chunks []relayChunk
	for _, chunk := range body.Chunks {
		ciphertext, err := base64.RawStdEncoding.DecodeString(chunk.Data)
		if err != nil {
			t.Fatal(err)
		}
		plain, err := share.Open(key, link.RelayID, chunk.Seq, ciphertext)
		if err != nil {
			t.Fatal(err)
		}
		var decoded relayChunk
		if err := json.Unmarshal(plain, &decoded); err != nil {
			t.Fatal(err)
		}
		chunks = append(chunks, decoded)
	}
	return chunks
}

func TestCreateRelayShareKeepsViewInEncryptedSnapshot(t *testing.T) {
	m, adapter, _ := freshnessFixture(t)
	const view = `{"showToolDetails":false,"compactToolCalls":true,"collapseAgentActivity":false,"showReasoning":false,"showMessageMetadata":true}`
	for _, tc := range []struct {
		name, body, wantView string
		status               int
	}{
		{"current view", `{"view":` + view + `}`, view, http.StatusCreated},
		{"bodyless client", "", "null", http.StatusCreated},
		{"malformed view", `{"view":{"showReasoning":"false"}}`, "", http.StatusBadRequest},
		{"oversized body", `{}` + strings.Repeat(" ", 4096), "", http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.body))
			m.handleCreateSessionShare(w, r, "session", adapter)
			if w.Code != tc.status {
				t.Fatalf("create = %d, want %d: %s", w.Code, tc.status, w.Body)
			}
			if tc.status != http.StatusCreated {
				return
			}
			var created shareLinkView
			if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
				t.Fatal(err)
			}
			links, err := m.Store.ListActiveShareLinks(t.Context(), "fake", "session")
			if err != nil {
				t.Fatal(err)
			}
			i := slices.IndexFunc(links, func(link state.ShareLink) bool { return link.Token == created.Token })
			if i == -1 {
				t.Fatal("created share not listed")
			}
			chunks := publishedChunks(t, links[i])
			if len(chunks) == 0 || len(chunks[0].Parts) == 0 {
				t.Fatal("snapshot lost its content")
			}
			got, err := json.Marshal(chunks[0].View)
			if err != nil || string(got) != tc.wantView {
				t.Fatalf("decrypted view = %s, %v; want %s", got, err, tc.wantView)
			}
		})
	}
}

func TestShareAppendFitsRelayChunkLimit(t *testing.T) {
	m, a, link := freshnessFixture(t, relay.Config{MaxChunkBytes: 32 << 10})
	link, err := m.createRelayShare(t.Context(), link, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	answer := addLargeTurn(a)
	if err := m.PublishCompletedTurn(t.Context(), a, "session"); err != nil {
		t.Fatal(err)
	}
	updated, _, err := m.Store.GetActiveShareLink(t.Context(), link.Token)
	if err != nil || updated.RelayLastSeq < 2 || !publishedMessages(t, link)[answer] {
		t.Fatalf("expected split append, last sequence=%d, error=%v", updated.RelayLastSeq, err)
	}
}

// advertise routes the module through a proxy that reports different limits
// than the relay enforces: created in the share allocation, current from the
// limits endpoint (nil passes through, an empty map reports no endpoint).
func advertise(t *testing.T, m *Module, created, current map[string]any) {
	t.Helper()
	target, err := url.Parse(m.RelayURL())
	if err != nil {
		t.Fatal(err)
	}
	upstream := httputil.NewSingleHostReverseProxy(target)
	upstream.ModifyResponse = func(resp *http.Response) error {
		override := created
		if resp.Request.Method == http.MethodGet && resp.Request.URL.Path == "/s/limits" {
			override = current
		} else if resp.Request.Method != http.MethodPost || resp.Request.URL.Path != "/s" {
			return nil
		}
		if override == nil {
			return nil
		}
		var body []byte
		if len(override) == 0 {
			resp.StatusCode, resp.Status = http.StatusNotFound, "404 Not Found"
		} else {
			var limits map[string]any
			if err := json.NewDecoder(resp.Body).Decode(&limits); err != nil {
				return err
			}
			for k, v := range override {
				limits[k] = v
			}
			if body, err = json.Marshal(limits); err != nil {
				return err
			}
		}
		resp.Body, resp.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
		resp.Header.Del("Content-Length")
		return nil
	}
	proxy := httptest.NewServer(upstream)
	t.Cleanup(proxy.Close)
	m.RelayURL = func() string { return proxy.URL }
}

// A relay can advertise a larger limit than it enforces, or lower it after
// the share was created. Rejected turns are rechunked, not lost, and later
// turns are not stuck behind them.
func TestShareAdaptsWhenRelayRejectsChunkSize(t *testing.T) {
	for _, tc := range []struct {
		name               string
		enforced, reported int64
		want               int64
	}{
		{"halves", 32 << 10, 1 << 20, 32 << 10},
		{"clamps to the minimum", 24 << 10, 32 << 10, minShareChunkBytes},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, a, link := freshnessFixture(t, relay.Config{MaxChunkBytes: tc.enforced})
			reported := map[string]any{"maxChunkBytes": tc.reported}
			advertise(t, m, reported, reported)
			link, err := m.createRelayShare(t.Context(), link, a, nil)
			if err != nil {
				t.Fatal(err)
			}
			first := addLargeTurn(a)
			if err := m.PublishCompletedTurn(t.Context(), a, "session"); err != nil {
				t.Fatal(err)
			}
			second := a.addTurn()
			if err := m.PublishCompletedTurn(t.Context(), a, "session"); err != nil {
				t.Fatal(err)
			}
			updated, _, err := m.Store.GetActiveShareLink(t.Context(), link.Token)
			if err != nil || updated.RelayMaxChunkBytes != tc.want {
				t.Fatalf("chunk limit = %d, want %d: %v", updated.RelayMaxChunkBytes, tc.want, err)
			}
			if seen := publishedMessages(t, link); !seen[first] || !seen[second] {
				t.Fatalf("published messages = %v", seen)
			}
		})
	}
}

// A batch is checked against the relay's current chunk-count limit before
// any of it is uploaded: raised limits are honored, and a batch that cannot
// fit leaves the share unchanged instead of exposing a partial turn.
func TestShareAppendChecksRelayChunkCountLimit(t *testing.T) {
	for _, tc := range []struct {
		name             string
		enforced         int
		created, current map[string]any
		large            bool
		lastSeq          int64
	}{
		{name: "raised since creation", enforced: 4, created: map[string]any{"maxChunks": 2}, lastSeq: 2},
		{name: "batch exceeds current limit", enforced: 2, large: true, lastSeq: 0},
		{name: "older relay, single-chunk turns", enforced: 4, created: map[string]any{"maxChunks": 2}, current: map[string]any{}, lastSeq: 2},
		{name: "older relay, lowered limit", enforced: 2, current: map[string]any{}, large: true, lastSeq: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, a, link := freshnessFixture(t, relay.Config{MaxChunks: tc.enforced, MaxChunkBytes: 32 << 10})
			advertise(t, m, tc.created, tc.current)
			link, err := m.createRelayShare(t.Context(), link, a, nil)
			if err != nil {
				t.Fatal(err)
			}
			var errs []error
			for range 2 {
				if tc.large {
					addLargeTurn(a)
				} else {
					a.addTurn()
				}
				errs = append(errs, m.PublishCompletedTurn(t.Context(), a, "session"))
			}
			updated, _, err := m.Store.GetActiveShareLink(t.Context(), link.Token)
			if err != nil || updated.RelayLastSeq != tc.lastSeq {
				t.Fatalf("last sequence = %d, want %d: %v", updated.RelayLastSeq, tc.lastSeq, err)
			}
			if tc.large {
				if errs[0] == nil {
					t.Fatal("expected the oversized batch to be rejected")
				}
				if pending, err := m.Store.PendingShareAppend(t.Context(), link.Token); err != nil || pending != nil {
					t.Fatalf("rejected batch left a pending append: %v", err)
				}
				if n := len(publishedMessages(t, link)); n != 2 {
					t.Fatalf("relay exposes %d messages, want only the snapshot's 2", n)
				}
			}
		})
	}
}

// A staged multi-chunk batch is checked against the relay's current limit
// before it is retried: the relay may have lowered it since staging.
func TestStagedBatchRetryChecksLoweredChunkCountLimit(t *testing.T) {
	m, a, link := freshnessFixture(t, relay.Config{MaxChunkBytes: 32 << 10})
	target, err := url.Parse(m.RelayURL())
	if err != nil {
		t.Fatal(err)
	}
	upstream := httputil.NewSingleHostReverseProxy(target)
	var mu sync.Mutex
	failPuts, maxChunks, puts := true, 0, 0
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		fail, limit := failPuts, maxChunks
		if r.Method == http.MethodPut {
			puts++
		}
		mu.Unlock()
		switch {
		case r.Method == http.MethodPut && fail:
			w.WriteHeader(http.StatusBadGateway) // never reaches the relay
		case r.URL.Path == "/s/limits" && limit > 0:
			_ = json.NewEncoder(w).Encode(map[string]any{"maxChunkBytes": 32 << 10, "maxChunks": limit})
		default:
			upstream.ServeHTTP(w, r)
		}
	}))
	defer proxy.Close()
	mu.Lock()
	failPuts = false
	mu.Unlock()
	m.RelayURL = func() string { return proxy.URL }
	if link, err = m.createRelayShare(t.Context(), link, a, nil); err != nil {
		t.Fatal(err)
	}
	addLargeTurn(a)
	mu.Lock()
	failPuts = true
	mu.Unlock()
	if err := m.PublishCompletedTurn(t.Context(), a, "session"); err == nil {
		t.Fatal("expected the first upload to fail")
	}
	mu.Lock()
	failPuts, maxChunks, puts = false, 2, 0
	mu.Unlock()
	if err := m.PublishCompletedTurn(t.Context(), a, "session"); err == nil {
		t.Fatal("expected the retry to be rejected before upload")
	}
	mu.Lock()
	retried := puts
	mu.Unlock()
	if retried != 0 {
		t.Fatalf("retry uploaded %d chunks past the lowered limit", retried)
	}
	if pending, err := m.Store.PendingShareAppend(t.Context(), link.Token); err != nil || pending == nil {
		t.Fatalf("staged batch was not kept for a later retry: %v", err)
	}
	if n := len(publishedMessages(t, link)); n != 2 {
		t.Fatalf("relay exposes %d messages, want only the snapshot's 2", n)
	}
}

// A staged batch sealed under a larger chunk limit is halved from that limit
// when the relay rejects it, not from the relay's lower current limit, so
// the turn is repacked into as few chunks as the relay now accepts.
func TestStagedBatchRejectionHalvesItsOwnChunkLimit(t *testing.T) {
	m, a, link := freshnessFixture(t, relay.Config{MaxChunkBytes: 64 << 10})
	target, err := url.Parse(m.RelayURL())
	if err != nil {
		t.Fatal(err)
	}
	upstream := httputil.NewSingleHostReverseProxy(target)
	var mu sync.Mutex
	failPuts, current := false, int64(128<<10)
	upstream.ModifyResponse = func(resp *http.Response) error {
		if resp.Request.Method != http.MethodPost || resp.Request.URL.Path != "/s" {
			return nil
		}
		var allocation map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&allocation); err != nil {
			return err
		}
		allocation["maxChunkBytes"] = 128 << 10
		body, err := json.Marshal(allocation)
		if err != nil {
			return err
		}
		resp.Body, resp.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
		resp.Header.Del("Content-Length")
		return nil
	}
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		fail, limit := failPuts, current
		mu.Unlock()
		switch {
		case r.Method == http.MethodPut && fail:
			w.WriteHeader(http.StatusBadGateway) // never reaches the relay
		case r.URL.Path == "/s/limits":
			_ = json.NewEncoder(w).Encode(map[string]any{"maxChunkBytes": limit, "maxChunks": 100})
		default:
			upstream.ServeHTTP(w, r)
		}
	}))
	defer proxy.Close()
	m.RelayURL = func() string { return proxy.URL }
	if link, err = m.createRelayShare(t.Context(), link, a, nil); err != nil {
		t.Fatal(err)
	}
	answer := a.addTurn()
	for i := range 16 {
		a.detail.Parts = append(a.detail.Parts, db.Part{ID: fmt.Sprintf("%s-%d", answer, i), MessageID: answer, Data: json.RawMessage(fmt.Sprintf(`{"type":"text","text":%q}`, strings.Repeat("a", 5000)))})
	}
	mu.Lock()
	failPuts = true
	mu.Unlock()
	if err := m.PublishCompletedTurn(t.Context(), a, "session"); err == nil {
		t.Fatal("expected the first upload to fail")
	}
	mu.Lock()
	failPuts, current = false, 64<<10
	mu.Unlock()
	if err := m.PublishCompletedTurn(t.Context(), a, "session"); err != nil {
		t.Fatal(err)
	}
	updated, _, err := m.Store.GetActiveShareLink(t.Context(), link.Token)
	if err != nil || updated.RelayMaxChunkBytes != 64<<10 {
		t.Fatalf("chunk limit = %d, want %d: %v", updated.RelayMaxChunkBytes, 64<<10, err)
	}
	if !publishedMessages(t, link)[answer] {
		t.Fatal("the rejected turn was not republished")
	}
}

// If the last reply of a staged batch is removed before the batch is
// retried, the next batch resumes after that reply's timestamp instead of
// republishing turns the replay already stored.
func TestReplayOfRemovedReplyDoesNotRepublishEarlierTurns(t *testing.T) {
	m, a, link := freshnessFixture(t, relay.Config{MaxChunkBytes: 32 << 10})
	target, err := url.Parse(m.RelayURL())
	if err != nil {
		t.Fatal(err)
	}
	upstream := httputil.NewSingleHostReverseProxy(target)
	var mu sync.Mutex
	failPuts, maxChunks := false, 100
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		fail, limit := failPuts, maxChunks
		mu.Unlock()
		switch {
		case r.Method == http.MethodPut && fail:
			w.WriteHeader(http.StatusBadGateway) // never reaches the relay
		case r.URL.Path == "/s/limits":
			_ = json.NewEncoder(w).Encode(map[string]any{"maxChunkBytes": 32 << 10, "maxChunks": limit})
		default:
			upstream.ServeHTTP(w, r)
		}
	}))
	defer proxy.Close()
	m.RelayURL = func() string { return proxy.URL }
	if link, err = m.createRelayShare(t.Context(), link, a, nil); err != nil {
		t.Fatal(err)
	}
	text := func(answer string, n int) {
		for i := range 3 {
			a.detail.Parts = append(a.detail.Parts, db.Part{ID: fmt.Sprintf("%s-%d", answer, i), MessageID: answer, Data: json.RawMessage(fmt.Sprintf(`{"type":"text","text":%q}`, strings.Repeat("a", n)))})
		}
	}
	// Turn x and the short turn removed later share one staged chunk.
	x := a.addTurn()
	text(x, 6000)
	removed := a.addTurn()
	mu.Lock()
	failPuts = true
	mu.Unlock()
	if err := m.PublishCompletedTurn(t.Context(), a, "session"); err == nil {
		t.Fatal("expected the first upload to fail")
	}
	a.detail.Messages = slices.DeleteFunc(a.detail.Messages, func(msg db.Message) bool { return msg.ID == removed })
	a.detail.Messages = append(a.detail.Messages,
		db.Message{ID: "user-replacement", TimeCreated: 100, Data: json.RawMessage(`{"role":"user"}`)},
		db.Message{ID: "replacement", TimeCreated: 101, Data: json.RawMessage(`{"role":"assistant"}`)},
	)
	a.detail.Parts = append(a.detail.Parts, db.Part{ID: "text-replacement", MessageID: "replacement", Data: json.RawMessage(`{"type":"text","text":""}`)})
	text("replacement", 6000)
	// Room for the staged batch and one more chunk.
	mu.Lock()
	failPuts, maxChunks = false, 3
	mu.Unlock()
	if err := m.PublishCompletedTurn(t.Context(), a, "session"); err != nil {
		t.Fatal(err)
	}
	if seen := publishedMessages(t, link); !seen[x] || !seen["replacement"] {
		t.Fatalf("published messages = %v", seen)
	}
}

// A relay that cannot report its current limits receives one turn per
// batch, so a stale chunk limit can never strand turns that fit alone.
func TestOlderRelayPublishesCoalescedTurnsOneAtATime(t *testing.T) {
	m, a, link := freshnessFixture(t, relay.Config{MaxChunkBytes: 32 << 10})
	advertise(t, m, nil, map[string]any{})
	link, err := m.createRelayShare(t.Context(), link, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	first, second := a.addTurn(), a.addTurn()
	if err := m.PublishCompletedTurn(t.Context(), a, "session"); err != nil {
		t.Fatal(err)
	}
	updated, _, err := m.Store.GetActiveShareLink(t.Context(), link.Token)
	if err != nil || updated.RelayLastSeq != 2 {
		t.Fatalf("last sequence = %d, want one chunk per turn: %v", updated.RelayLastSeq, err)
	}
	if seen := publishedMessages(t, link); !seen[first] || !seen[second] {
		t.Fatalf("published messages = %v", seen)
	}
}

// Turns that need separate chunks are staged separately. If the first
// upload fails and the relay then has room for only one more chunk, the
// first turn still publishes.
func TestSeparateTurnsAreStagedSeparately(t *testing.T) {
	m, a, link := freshnessFixture(t, relay.Config{MaxChunkBytes: 32 << 10})
	target, err := url.Parse(m.RelayURL())
	if err != nil {
		t.Fatal(err)
	}
	upstream := httputil.NewSingleHostReverseProxy(target)
	var mu sync.Mutex
	failPuts, maxChunks := false, 100
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		fail, limit := failPuts, maxChunks
		mu.Unlock()
		switch {
		case r.Method == http.MethodPut && fail:
			w.WriteHeader(http.StatusBadGateway) // never reaches the relay
		case r.URL.Path == "/s/limits":
			_ = json.NewEncoder(w).Encode(map[string]any{"maxChunkBytes": 32 << 10, "maxChunks": limit})
		default:
			upstream.ServeHTTP(w, r)
		}
	}))
	defer proxy.Close()
	m.RelayURL = func() string { return proxy.URL }
	if link, err = m.createRelayShare(t.Context(), link, a, nil); err != nil {
		t.Fatal(err)
	}
	var answers []string
	for range 2 {
		answer := a.addTurn()
		for i := range 3 {
			a.detail.Parts = append(a.detail.Parts, db.Part{ID: fmt.Sprintf("%s-%d", answer, i), MessageID: answer, Data: json.RawMessage(fmt.Sprintf(`{"type":"text","text":%q}`, strings.Repeat("a", 6000)))})
		}
		answers = append(answers, answer)
	}
	mu.Lock()
	failPuts = true
	mu.Unlock()
	if err := m.PublishCompletedTurn(t.Context(), a, "session"); err == nil {
		t.Fatal("expected the first upload to fail")
	}
	mu.Lock()
	failPuts, maxChunks = false, 2
	mu.Unlock()
	if err := m.PublishCompletedTurn(t.Context(), a, "session"); err == nil {
		t.Fatal("expected the second turn to exceed the lowered limit")
	}
	if seen := publishedMessages(t, link); !seen[answers[0]] || seen[answers[1]] {
		t.Fatalf("published messages = %v", seen)
	}
}

// With one sequence left, turns that fit one chunk together are both
// published instead of leaving the second behind.
func TestShareFillsLastSequenceWithPackedTurns(t *testing.T) {
	m, a, link := freshnessFixture(t, relay.Config{MaxChunks: 2})
	link, err := m.createRelayShare(t.Context(), link, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	first, second := a.addTurn(), a.addTurn()
	if err := m.PublishCompletedTurn(t.Context(), a, "session"); err != nil {
		t.Fatal(err)
	}
	if seen := publishedMessages(t, link); !seen[first] || !seen[second] {
		t.Fatalf("published messages = %v", seen)
	}
}

func TestShareRetriesIdenticalCiphertextAfterUncertainWrite(t *testing.T) {
	m, a, link := freshnessFixture(t)
	var attempts [][]byte
	var mu sync.Mutex
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var lost bool
		if r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/1") {
			mu.Lock()
			attempts = append(attempts, body)
			lost = len(attempts) == 1
			mu.Unlock()
		}
		req, err := http.NewRequestWithContext(r.Context(), r.Method, m.RelayURL()+r.URL.RequestURI(), bytes.NewReader(body))
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		req.Header = r.Header.Clone()
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		// Store the write but lose the success response.
		if lost && resp.StatusCode == http.StatusNoContent {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	defer proxy.Close()
	publisher := NewModule(Deps{Store: m.Store, RelayURL: func() string { return proxy.URL }})
	if _, err := publisher.createRelayShare(t.Context(), link, a, nil); err != nil {
		t.Fatal(err)
	}
	a.addTurn()
	if err := publisher.PublishCompletedTurn(t.Context(), a, "session"); err == nil {
		t.Fatal("expected the relay write to fail")
	}
	a.detail.Session.Title = "changed after uncertain write"
	// Lose all in-memory publisher state before retrying.
	publisher = NewModule(publisher.Deps)
	if err := publisher.PublishCompletedTurn(t.Context(), a, "session"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(attempts) != 2 || !bytes.Equal(attempts[0], attempts[1]) {
		t.Fatal("retry changed the ciphertext at the same sequence")
	}
}

func TestOverlappingSharePublishesUseDistinctSequences(t *testing.T) {
	m, a, link := freshnessFixture(t)
	link, err := m.createRelayShare(t.Context(), link, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	a.turnOnRefresh = true
	start := make(chan struct{})
	done := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			done <- m.PublishCompletedTurn(t.Context(), a, "session")
		}()
	}
	close(start)
	for range 2 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	assertRelayFinalAnswer(t, link, 1)
	assertRelayFinalAnswer(t, link, 2)
}

func TestSharesFromBeforeTurnTrackingAreNotUpdated(t *testing.T) {
	for _, platform := range []string{"fake", "r-box:fake"} {
		t.Run(platform, func(t *testing.T) {
			m, a, _ := freshnessFixture(t)
			a.PlatformID = platform
			link, err := m.Store.CreateShareLink(t.Context(), platform, "session", 0)
			if err != nil {
				t.Fatal(err)
			}
			if link, err = m.createRelayShare(t.Context(), link, a, nil); err != nil {
				t.Fatal(err)
			}
			if _, err := m.Store.SQL().Exec(`UPDATE share_link SET relay_follows_turns=0 WHERE token=?`, link.Token); err != nil {
				t.Fatal(err)
			}
			a.addTurn()
			if err := m.PublishCompletedTurn(t.Context(), a, "session"); err != nil {
				t.Fatal(err)
			}
			updated, _, err := m.Store.GetActiveShareLink(t.Context(), link.Token)
			if err != nil || updated.RelayLastSeq != 0 {
				t.Fatalf("legacy link was updated to sequence %d: %v", updated.RelayLastSeq, err)
			}
		})
	}
}

// The retained transcript still has an empty streaming answer until ingestion
// acknowledges a refresh, even though the native turn has already gone idle.
type delayedHistoryAdapter struct {
	platformtest.Fake
	detail      *platforms.SessionDetail
	refreshes   int
	refreshErr  error
	refreshedID string
	// turnOnRefresh starts a new turn before each refresh completes it.
	turnOnRefresh bool
}

func (*delayedHistoryAdapter) MarkSessionDirty(string) {}

func (a *delayedHistoryAdapter) RefreshSession(ctx context.Context, id string) error {
	a.refreshes++
	a.refreshedID = id
	if err := ctx.Err(); err != nil {
		return err
	}
	if a.refreshErr != nil {
		return a.refreshErr
	}
	if a.turnOnRefresh {
		a.addTurn()
	}
	for i, msg := range a.detail.Messages {
		if string(msg.Data) == `{"role":"assistant"}` {
			a.detail.Messages[i].Data = json.RawMessage(`{"role":"assistant","finish":"stop"}`)
		}
	}
	for i, part := range a.detail.Parts {
		if string(part.Data) == `{"type":"text","text":""}` {
			a.detail.Parts[i].Data = json.RawMessage(`{"type":"text","text":"completed final answer"}`)
		}
	}
	return nil
}

// addTurn appends a prompt and an unfinished answer, which the next refresh
// completes, and returns the answer's message ID.
func (a *delayedHistoryAdapter) addTurn() string {
	n := len(a.detail.Messages)
	prompt, answer := fmt.Sprintf("user-%d", n), fmt.Sprintf("answer-%d", n)
	a.detail.Messages = append(a.detail.Messages,
		db.Message{ID: prompt, TimeCreated: int64(n + 1), Data: json.RawMessage(`{"role":"user"}`)},
		db.Message{ID: answer, TimeCreated: int64(n + 2), Data: json.RawMessage(`{"role":"assistant"}`)},
	)
	a.detail.Parts = append(a.detail.Parts, db.Part{ID: "text-" + answer, MessageID: answer, Data: json.RawMessage(`{"type":"text","text":""}`)})
	return answer
}

func freshnessFixture(t *testing.T, configs ...relay.Config) (*Module, *delayedHistoryAdapter, state.ShareLink) {
	t.Helper()
	disk, err := share.NewDiskStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var config relay.Config
	if len(configs) != 0 {
		config = configs[0]
	}
	config.Store = disk
	handler, err := relay.New(config)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)
	store := statetest.Open(t)
	link, err := store.CreateShareLink(t.Context(), "fake", "session", 0)
	if err != nil {
		t.Fatal(err)
	}
	a := &delayedHistoryAdapter{detail: &platforms.SessionDetail{
		Session: &db.Session{ID: "session"},
		Messages: []db.Message{
			{ID: "user", TimeCreated: 1, Data: json.RawMessage(`{"role":"user"}`)},
			{ID: "answer", TimeCreated: 2, Data: json.RawMessage(`{"role":"assistant"}`)},
		},
		Parts: []db.Part{{ID: "text", MessageID: "answer", Data: json.RawMessage(`{"type":"text","text":""}`)}},
	}}
	a.PlatformID = "fake"
	a.SessionFn = func(string) (*platforms.SessionDetail, error) { return a.detail, nil }
	m := NewModule(Deps{Store: store, RelayURL: func() string { return ts.URL }})
	return m, a, link
}

func assertRelayFinalAnswer(t *testing.T, link state.ShareLink, seq uint64) {
	t.Helper()
	resp, err := http.Get(link.RelayURL + "/s/" + link.RelayID + "?from=0")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body struct {
		Chunks []struct {
			Seq  uint64 `json:"seq"`
			Data string `json:"data"`
		} `json:"chunks"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	key, err := share.ParseKey(link.RelayKey)
	if err != nil {
		t.Fatal(err)
	}
	for _, chunk := range body.Chunks {
		if chunk.Seq != seq {
			continue
		}
		ciphertext, err := base64.RawStdEncoding.DecodeString(chunk.Data)
		if err != nil {
			t.Fatal(err)
		}
		plain, err := share.Open(key, link.RelayID, seq, ciphertext)
		if err != nil {
			t.Fatal(err)
		}
		var decoded relayChunk
		if err := json.Unmarshal(plain, &decoded); err != nil {
			t.Fatal(err)
		}
		var part struct {
			Text string `json:"text"`
		}
		if len(decoded.Parts) != 1 {
			t.Fatalf("relay chunk %d has %d parts, want 1", seq, len(decoded.Parts))
		}
		if err := json.Unmarshal(decoded.Parts[0].Data, &part); err != nil {
			t.Fatal(err)
		}
		var message db.MessageData
		if err := json.Unmarshal(decoded.Messages[len(decoded.Messages)-1].Data, &message); err != nil {
			t.Fatal(err)
		}
		if part.Text != "completed final answer" || message.Finish != "stop" {
			t.Fatalf("relay chunk %d is missing the completed final answer: %s", seq, plain)
		}
		return
	}
	t.Fatalf("relay chunk %d missing", seq)
}

func TestRelayReadsRefreshedHistory(t *testing.T) {
	for _, incremental := range []bool{false, true} {
		name := "snapshot"
		if incremental {
			name = "completed turn"
		}
		t.Run(name, func(t *testing.T) {
			m, a, link := freshnessFixture(t)
			link, err := m.createRelayShare(t.Context(), link, a, nil)
			if err != nil {
				t.Fatal(err)
			}
			seq := uint64(0)
			if incremental {
				// The next turn's final answer is still awaiting ingestion.
				a.addTurn()
				if err := m.PublishCompletedTurn(t.Context(), a, "session"); err != nil {
					t.Fatal(err)
				}
				seq = 1
			}
			assertRelayFinalAnswer(t, link, seq)
			if a.refreshes != int(seq)+1 {
				t.Fatalf("refresh count = %d, want %d", a.refreshes, seq+1)
			}
			if a.refreshedID != "session" {
				t.Fatalf("refreshed session %q, want session", a.refreshedID)
			}
		})
	}
}

func TestRelayDoesNotPublishWhenHistoryRefreshFails(t *testing.T) {
	m, a, link := freshnessFixture(t)
	want := errors.New("ingestion unavailable")
	a.refreshErr = want
	if _, err := m.createRelayShare(t.Context(), link, a, nil); !errors.Is(err, want) {
		t.Fatalf("snapshot error = %v, want %v", err, want)
	}
	a.refreshErr = nil
	link, err := m.createRelayShare(t.Context(), link, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	a.refreshErr = want
	if err := m.PublishCompletedTurn(t.Context(), a, "session"); !errors.Is(err, want) {
		t.Fatalf("completed turn error = %v, want %v", err, want)
	}
	stored, ok, err := m.Store.GetActiveShareLink(t.Context(), link.Token)
	if err != nil || !ok || stored.RelayLastSeq != 0 {
		t.Fatalf("failed refresh advanced relay sequence: %+v, %v", stored, err)
	}
}

func TestRelayRefreshHonorsCancellation(t *testing.T) {
	m, a, link := freshnessFixture(t)
	if _, err := m.createRelayShare(t.Context(), link, a, nil); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := refreshedShareDetail(ctx, a, "session"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled history refresh = %v", err)
	}
}

func TestUnsharedSessionDoesNotRefreshHistory(t *testing.T) {
	m, a, _ := freshnessFixture(t)
	if err := m.PublishCompletedTurn(t.Context(), a, "unshared"); err != nil {
		t.Fatal(err)
	}
	if a.refreshes != 0 {
		t.Fatalf("unshared session refreshed history %d times", a.refreshes)
	}
}
