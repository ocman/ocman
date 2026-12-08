package pluginsmod

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/tasksvc"
	plugins "github.com/ocman/ocman/sdk/protocol"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

type outboxScheduleCounter struct {
	manager *tasksvc.Manager
	wakes   atomic.Int64
}

func (c *outboxScheduleCounter) ObserveSchedule(ctx context.Context, s module.Schedule, work func(context.Context) error) error {
	c.wakes.Add(1)
	return c.manager.ObserveSchedule(ctx, s, work)
}

// TestMeasureOutboxIdle runs the actual pumps and task receipt observer against
// temporary SQLite. Only time is virtual; counters count executed statements,
// not physical disk I/O. Startup, shutdown and the hourly prune are excluded.
func TestMeasureOutboxIdle(t *testing.T) {
	spans := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans))
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() {
		otel.SetTracerProvider(previous)
		_ = provider.Shutdown(context.Background())
	})
	synctest.Test(t, func(t *testing.T) {
		var reads, writes int
		db, err := state.Open(filepath.Join(t.TempDir(), "state.db"), Schema, tasksvc.Schema)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		manager := tasksvc.New(db, 1)
		if err := manager.Start(t.Context()); err != nil {
			t.Fatal(err)
		}
		defer manager.Stop()
		counter := &outboxScheduleCounter{manager: manager}
		ctx, cancel := context.WithCancel(module.WithScheduleObserver(t.Context(), counter))
		defer cancel()
		m := NewModule(Deps{Store: db})
		go m.conversationOutbox.run(ctx)
		go m.sessionOutbox.run(ctx)
		synctest.Wait()
		spans.Reset()
		counter.wakes.Store(0)
		time.Sleep(10*time.Minute + time.Millisecond)
		synctest.Wait()
		for _, span := range spans.Ended() {
			switch span.Name() {
			case "sql.conn.query":
				reads++
			case "sql.conn.exec":
				writes++
			}
		}
		t.Logf("10 idle minutes: %d wakeups, %d SQL reads, %d SQL writes", counter.wakes.Load(), reads, writes)
		if counter.wakes.Load() > 20 || reads > 40 || writes > 80 {
			t.Error("idle pumps exceeded the one-minute sweep budget")
		}
		cancel()
		synctest.Wait()
	})
}

// TestMeasureOutboxRetry puts both first failures one second out of phase
// with the old ticker. The value reported is lateness relative to the persisted
// deadline, not the five-second backoff itself.
func TestMeasureOutboxRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db := openStore(t)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		m := NewModule(Deps{Store: db})
		m.Bind(ctx)
		const pluginID = "org.example.outbox"
		registerOutboxPlugin(t, db, pluginID, true)
		replies, completions := make(chan time.Time, 1), make(chan time.Time, 1)
		m.conversationOutbox.enqueue = func(state.PluginConversationDelivery) { replies <- time.Now() }
		m.sessionOutbox.enqueue = func(PluginSessionCompletion) { completions <- time.Now() }
		go m.conversationOutbox.run(ctx)
		go m.sessionOutbox.run(ctx)
		synctest.Wait()
		time.Sleep(time.Second)
		reply, completion := appendOutboxRows(t, m, pluginID, "recipient", "first")
		if _, err := db.FailPluginConversationReply(ctx, reply, "fixture", outboxRetryBase, outboxMaxAttempts); err != nil {
			t.Fatal(err)
		}
		if _, err := m.plugins.FailPluginSessionCompletion(ctx, completion, "fixture", outboxRetryBase, outboxMaxAttempts); err != nil {
			t.Fatal(err)
		}
		m.conversationOutbox.kick()
		m.sessionOutbox.kick()
		for i, item := range []struct {
			table string
			id    int64
			seen  <-chan time.Time
		}{{"plugin_conversation_outbox", reply, replies}, {"plugin_session_outbox", completion, completions}} {
			var deadline int64
			if err := db.SQL().QueryRowContext(ctx, fmt.Sprintf("SELECT next_attempt_at FROM %s WHERE id=?", item.table), item.id).Scan(&deadline); err != nil {
				t.Fatal(err)
			}
			select {
			case seen := <-item.seen:
				late := seen.Sub(time.UnixMilli(deadline))
				t.Logf("%s: retry lateness %s", item.table, late)
				if late != 0 {
					t.Errorf("outbox %d did not wake at its persisted deadline", i)
				}
			case <-time.After(15 * time.Second):
				t.Fatalf("no retry: %s", item.table)
			}
		}
		cancel()
		synctest.Wait()
		m.workers.Close()
	})
}

func registerOutboxPlugin(t *testing.T, db *state.DB, id string, enabled bool) {
	t.Helper()
	d := plugins.Description{ID: id, Name: "Fixture", Version: "1", Protocol: plugins.Version{Major: 1}, Scope: plugins.ScopeOwner, MaxConcurrency: 1,
		Capabilities:    []plugins.Capability{plugins.SessionCapability, plugins.ConversationCapability},
		RequestedGrants: []string{plugins.SessionRunGrant, plugins.ConversationSessionGrant},
		Settings:        []plugins.Setting{{Key: "project", Label: "Project", Type: "string", Required: true}}}
	if err := db.DiscoverPlugin(t.Context(), d, "/unused/"+id, strings.Repeat("a", 64), nil); err != nil {
		t.Fatal(err)
	}
	if enabled {
		if err := db.SetPluginEnabled(t.Context(), id, true, d.RequestedGrants); err != nil {
			t.Fatal(err)
		}
	}
}

func appendOutboxRows(t *testing.T, m *Module, pluginID, group, turn string) (int64, int64) {
	t.Helper()
	r, err := m.store.AppendPluginConversationReply(t.Context(), state.PluginConversationKey{PluginID: pluginID, AccountID: "fixture", ThreadID: group}, turn, "reply")
	if err != nil || r == 0 {
		t.Fatalf("append reply: %d %v", r, err)
	}
	c, err := m.plugins.AppendPluginSessionCompletion(t.Context(), pluginID, "fixture", group, turn, "completion")
	if err != nil || c == 0 {
		t.Fatalf("append completion: %d %v", c, err)
	}
	return r, c
}
