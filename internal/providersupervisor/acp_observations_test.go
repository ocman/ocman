package providersupervisor

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/providerprotocol"
)

func TestPublishACPCompactionStatus(t *testing.T) {
	s, err := New(t.TempDir(), Backend{})
	if err != nil {
		t.Fatal(err)
	}
	err = s.Publish(providerprotocol.Event{Type: providerprotocol.EventSessionCompaction,
		Properties: json.RawMessage(`{"sessionID":"thread","id":"compact","status":"completed","observedAt":1}`)}, nil)
	if err != nil {
		t.Fatal(err)
	}
}

func TestNoticeIsLiveOnlyAndDoesNotAdvanceDurableCursor(t *testing.T) {
	s, err := New(t.TempDir(), Backend{})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(s)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	open := func(path string) *bufio.Scanner {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = resp.Body.Close() })
		reader := bufio.NewScanner(resp.Body)
		if !reader.Scan() || reader.Text() != ": connected" || !reader.Scan() {
			t.Fatal("no stream greeting")
		}
		return reader
	}
	s.PublishNotice(providerprotocol.SessionNotice{SessionID: "thread", Title: "before connection"})
	live := open("/events?notices=1")
	legacy := open("/events")
	headless := open("/events?consumer=headless&notices=1")
	s.PublishNotice(providerprotocol.SessionNotice{SessionID: "thread", Title: "visible now"})
	if !live.Scan() || !strings.HasPrefix(live.Text(), "data: ") || !strings.Contains(live.Text(), "visible now") || !live.Scan() || live.Text() != "" {
		t.Fatalf("notice must have data but no SSE id: %q, %v", live.Text(), live.Err())
	}
	resumed := open("/events?after=0&notices=1")
	publish(t, s, "session.status", `{"sessionID":"thread","status":{"type":"busy"}}`)
	for _, reader := range []*bufio.Scanner{live, legacy, headless, resumed} {
		if !reader.Scan() || reader.Text() != "id: 1" || !reader.Scan() || !strings.Contains(reader.Text(), "session.status") {
			t.Fatalf("expected first durable event without replayed notices: %q, %v", reader.Text(), reader.Err())
		}
	}
}
