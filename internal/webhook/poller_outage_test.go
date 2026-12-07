package webhook

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
)

func TestPollerBacksOffAndLogsPersistentRelayFailureOnce(t *testing.T) {
	f := newPollingFixture(t)
	previous := log.StandardLogger().ReplaceHooks(make(log.LevelHooks))
	t.Cleanup(func() { log.StandardLogger().ReplaceHooks(previous) })
	hook := logtest.NewGlobal()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var attempts []time.Duration
		start := time.Now()
		f.poller.HTTP.Transport = webhookRoundTrip(func(r *http.Request) (*http.Response, error) {
			attempts = append(attempts, time.Since(start))
			return &http.Response{StatusCode: http.StatusForbidden, Body: io.NopCloser(strings.NewReader("SECRET relay response")), Header: make(http.Header), Request: r}, nil
		})
		go f.poller.Run(ctx)
		time.Sleep(2 * time.Minute)
		cancel()
		synctest.Wait()
		want := []time.Duration{0, 15 * time.Second, 45 * time.Second, 105 * time.Second}
		if len(attempts) != len(want) {
			t.Fatalf("persistent failure made %d requests, want %d with backoff: %v", len(attempts), len(want), attempts)
		}
		for i := range want {
			if attempts[i] != want[i] {
				t.Fatalf("attempt %d at %v, want %v", i, attempts[i], want[i])
			}
		}
	})
	entries := hook.AllEntries()
	if len(entries) != 1 || entries[0].Data["status"] != http.StatusForbidden {
		t.Fatalf("want one warning with safe HTTP status, got %+v", entries)
	}
	text, err := entries[0].String()
	if err != nil || strings.Contains(text, "SECRET") || strings.Contains(text, "relay.invalid") {
		t.Fatalf("warning leaked relay details: %q %v", text, err)
	}
}
