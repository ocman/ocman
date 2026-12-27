package notifications

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func alert(session, kind string) Candidate {
	tag := "ocman:local:" + session + ":" + kind
	return Candidate{Key: tag + ":event", Notification: Notification{Title: session, Tag: tag, Kind: kind}}
}

// resolvedFixture delivers the given alerts to one subscribed device.
func resolvedFixture(t *testing.T, alerts ...Candidate) (*Module, *[]Candidate, string) {
	t.Helper()
	m := fixture(t)
	sub := subscription(t)
	if err := m.store.save(t.Context(), sub); err != nil {
		t.Fatal(err)
	}
	current := &[]Candidate{}
	m.d.Owners = func() []string { return []string{"local"} }
	m.d.Snapshot = func(context.Context) ([]Candidate, error) { return *current, nil }
	m.client.Transport = transport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusCreated, Body: http.NoBody}, nil
	})
	mustTick(t, m)
	*current = alerts
	mustTick(t, m)
	if err := m.deliver(t.Context()); err != nil {
		t.Fatal(err)
	}
	return m, current, sub.Endpoint
}

func mustTick(t *testing.T, m *Module) {
	t.Helper()
	if err := m.tick(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func sentWith(t *testing.T, m *Module, endpoint string, c Candidate) Notification {
	t.Helper()
	data, err := json.Marshal(c.Notification)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := m.payload(t.Context(), delivery{endpoint: endpoint, event: c.Key, payload: string(data)})
	if err != nil {
		t.Fatal(err)
	}
	var n Notification
	if err := json.Unmarshal(payload, &n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestPushListsAlertsResolvedSinceTheyWereSent(t *testing.T) {
	answered, read, unread := alert("a", "prompt"), alert("b", "completed"), alert("c", "completed")
	m, current, endpoint := resolvedFixture(t, answered, read, unread)
	next := alert("d", "prompt")
	*current = []Candidate{unread, next}
	mustTick(t, m)
	n := sentWith(t, m, endpoint, next)
	slices.Sort(n.Resolved)
	if want := []string{answered.Notification.Tag, read.Notification.Tag}; !slices.Equal(n.Resolved, want) {
		t.Fatalf("resolved = %v, want %v", n.Resolved, want)
	}
	if n.SentAt == 0 || n.Title != "d" {
		t.Fatalf("payload lost its alert or send time: %+v", n)
	}
	// Another device never showed them.
	if n := sentWith(t, m, "https://web.push.apple.com/other", next); len(n.Resolved) != 0 {
		t.Fatalf("resolved alerts from another device: %v", n.Resolved)
	}
}

func TestPushDoesNotResolveAlertsItCannotJudge(t *testing.T) {
	old, next := alert("a", "prompt"), alert("d", "prompt")

	t.Run("no check since restart", func(t *testing.T) {
		m, _, endpoint := resolvedFixture(t, old)
		if n := sentWith(t, New(m.d), endpoint, next); len(n.Resolved) != 0 {
			t.Fatal(n.Resolved)
		}
	})
	t.Run("failed check", func(t *testing.T) {
		m, _, endpoint := resolvedFixture(t, old)
		m.d.Snapshot = func(context.Context) ([]Candidate, error) { return nil, errors.New("offline") }
		if err := m.tick(t.Context()); err == nil {
			t.Fatal("snapshot error hidden")
		}
		if n := sentWith(t, m, endpoint, next); len(n.Resolved) != 0 {
			t.Fatal(n.Resolved)
		}
	})
	// A disconnected machine leaves the snapshot without an error.
	for name, owners := range map[string][][]string{
		"disconnected":                {{}, {}},
		"disconnected during a check": {{"local"}, {}},
		"reconnected during a check":  {{}, {"local"}},
	} {
		t.Run(name, func(t *testing.T) {
			m, current, endpoint := resolvedFixture(t, old)
			*current = nil
			calls := 0
			m.d.Owners = func() []string { calls++; return owners[calls-1] }
			mustTick(t, m)
			if n := sentWith(t, m, endpoint, next); len(n.Resolved) != 0 {
				t.Fatal(n.Resolved)
			}
		})
	}
}

func TestResolvedAlertsStayWithinThePushSizeLimit(t *testing.T) {
	var alerts []Candidate
	for i := range 32 {
		alerts = append(alerts, alert(fmt.Sprintf("%03d-%s", i, strings.Repeat("s", 200)), "completed"))
	}
	m, current, endpoint := resolvedFixture(t, alerts...)
	if _, err := m.store.db.Exec(`UPDATE push_delivery SET created_at=created_at-1000 WHERE event<>?`, alerts[20].Key); err != nil {
		t.Fatal(err)
	}
	next := alert("d", "prompt")
	next.Notification.Title = strings.Repeat("😀", 160)
	*current = []Candidate{next}
	mustTick(t, m)
	n := sentWith(t, m, endpoint, next)
	data, _ := json.Marshal(n)
	if len(data) > maxPayload || len(n.Resolved) == 0 || len(n.Resolved) == len(alerts) {
		t.Fatalf("payload=%d bytes, resolved=%d", len(data), len(n.Resolved))
	}
	if n.Resolved[0] != alerts[20].Notification.Tag {
		t.Fatalf("newest alert not listed first: %s", n.Resolved[0])
	}
	// The encrypted request must be accepted at this size.
	if err := m.deliver(t.Context()); err != nil {
		t.Fatal(err)
	}
	var done bool
	if err := m.store.db.QueryRow(`SELECT done FROM push_delivery WHERE event=?`, next.Key).Scan(&done); err != nil || !done {
		t.Fatalf("large push not delivered: done=%v err=%v", done, err)
	}
}

func TestPayloadSurfacesFailures(t *testing.T) {
	m, _, endpoint := resolvedFixture(t)
	if _, err := m.payload(t.Context(), delivery{endpoint: endpoint, payload: "{"}); err == nil {
		t.Fatal("corrupt payload hidden")
	}
	if err := m.store.db.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := m.payload(t.Context(), delivery{endpoint: endpoint, payload: "{}"}); err == nil {
		t.Fatal("closed database hidden")
	}
}
