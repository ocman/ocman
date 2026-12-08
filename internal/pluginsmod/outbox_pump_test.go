package pluginsmod

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ocman/ocman/internal/platforms/identity"
	"github.com/ocman/ocman/internal/state"
	plugins "github.com/ocman/ocman/sdk/protocol"
)

func TestConversationPumpPassesPausedHeads(t *testing.T) {
	db := openStore(t)
	m := NewModule(Deps{Store: db})
	const enabled, paused = "org.example.active", "org.example.paused"
	registerOutboxPlugin(t, db, enabled, true)
	registerOutboxPlugin(t, db, paused, false)
	for i := range outboxDeliveryBatch {
		appendOutboxRows(t, m, paused, fmt.Sprintf("thread-%d", i), fmt.Sprintf("turn-%d", i))
	}
	want, _ := appendOutboxRows(t, m, enabled, "ready", "ready-turn")
	var got []int64
	m.conversationOutbox.enqueue = func(d state.PluginConversationDelivery) { got = append(got, d.ID) }
	m.conversationOutbox.pump(t.Context())
	if !slices.Equal(got, []int64{want}) {
		t.Fatalf("admitted %v, want only conversation %d behind paused page", got, want)
	}
}

func TestOutboxKeepsKnownDeadlineOnLaterPageError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		due := time.Now().Add(time.Second)
		rows := make([]pumpRow, outboxDeliveryBatch)
		for i := range rows {
			rows[i] = pumpRow{int64(i + 1), "plugin"}
		}
		o := &outbox[pumpRow]{
			page: func(_ context.Context, after int64, _ int, _ int64) ([]pumpRow, error) {
				if after == 0 {
					return rows, nil
				}
				return nil, errors.New("fixture page error")
			},
			row:     func(r pumpRow) (int64, string, int64) { return r.id, r.plugin, due.UnixMilli() },
			allowed: func(context.Context, string) (bool, error) { return true, nil },
		}
		if got := o.pump(t.Context()); !got.Equal(due) {
			t.Fatalf("next wake %s, want known deadline %s", got, due)
		}
	})
}

type pumpRow struct {
	id     int64
	plugin string
}

func TestOutboxesWakeAndRecover(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db := openStore(t)
		ctx, cancel := context.WithCancel(t.Context())
		defer func() { cancel(); synctest.Wait() }()
		const enabled, paused = "org.example.active", "org.example.paused"
		registerOutboxPlugin(t, db, enabled, true)
		registerOutboxPlugin(t, db, paused, false)
		// Persist work before constructing the runner, as after a restart.
		writer := NewModule(Deps{Store: db})
		r1, c1 := appendOutboxRows(t, writer, enabled, "ordered", "turn-1")
		r2, c2 := appendOutboxRows(t, writer, enabled, "ordered", "turn-2")
		r3, c3 := appendOutboxRows(t, writer, enabled, "other", "turn-3")
		r4, c4 := appendOutboxRows(t, writer, paused, "paused", "turn-4")

		m := NewModule(Deps{Store: db})
		replies, completions := make(chan int64, 16), make(chan int64, 16)
		m.conversationOutbox.enqueue = func(d state.PluginConversationDelivery) { replies <- d.ID }
		m.sessionOutbox.enqueue = func(d PluginSessionCompletion) { completions <- d.ID }
		go m.conversationOutbox.run(ctx)
		go m.sessionOutbox.run(ctx)
		assert := func(wantReplies, wantCompletions []int64) {
			t.Helper()
			synctest.Wait()
			drain := func(ch <-chan int64) (ids []int64) {
				for len(ch) > 0 {
					ids = append(ids, <-ch)
				}
				return ids
			}
			if r, c := drain(replies), drain(completions); !slices.Equal(r, wantReplies) || !slices.Equal(c, wantCompletions) {
				t.Fatalf("admitted replies %v, completions %v; want %v, %v", r, c, wantReplies, wantCompletions)
			}
		}
		assert([]int64{r1, r3}, []int64{c1, c3})
		m.kickOutboxes()
		assert(nil, nil) // neither an active claim nor its follower can be admitted

		if err := db.AckPluginConversationReply(ctx, r1); err != nil {
			t.Fatal(err)
		}
		if err := m.plugins.AckPluginSessionCompletion(ctx, c1); err != nil {
			t.Fatal(err)
		}
		m.conversationOutbox.settled(r1, true)
		m.sessionOutbox.settled(c1, true)
		assert([]int64{r2}, []int64{c2}) // acknowledgment advanced only its group

		// A failed local settlement leaves the due row pending. Keep the short
		// recovery timer without a hot loop or consuming an attempt.
		m.conversationOutbox.settled(r3, false)
		m.sessionOutbox.settled(c3, false)
		assert(nil, nil)
		time.Sleep(outboxRecoveryDelay)
		assert([]int64{r3}, []int64{c3})

		if err := db.SetPluginEnabled(ctx, paused, true, []string{plugins.SessionRunGrant, plugins.ConversationSessionGrant}); err != nil {
			t.Fatal(err)
		}
		assert(nil, nil)
		m.recordPluginProcessHealth(paused, plugins.Health{Status: "ready", RestartCount: 1})
		assert([]int64{r4}, []int64{c4}) // reconnected process wakes both pumps

		r5, c5 := appendOutboxRows(t, m, enabled, "new", "turn-5")
		m.kickOutboxes()
		assert([]int64{r5}, []int64{c5}) // first delivery needs no timer

		r6, c6 := appendOutboxRows(t, m, enabled, "missed", "turn-6")
		time.Sleep(outboxSafetySweep - time.Millisecond)
		assert(nil, nil)
		time.Sleep(time.Millisecond)
		assert([]int64{r6}, []int64{c6}) // missed notification is not lost work

		cancel()
		appendOutboxRows(t, m, enabled, "shutdown", "turn-7")
		m.kickOutboxes()
		time.Sleep(2 * outboxSafetySweep)
		assert(nil, nil)
	})
}

func TestOutboxIgnoresIneligibleRetryDeadlines(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db := openStore(t)
		m := NewModule(Deps{Store: db})
		ctx := t.Context()
		const enabled, paused = "org.example.active", "org.example.paused"
		registerOutboxPlugin(t, db, enabled, true)
		registerOutboxPlugin(t, db, paused, false)
		deadReply, deadCompletion := appendOutboxRows(t, m, enabled, "ordered", "dead")
		if _, err := db.FailPluginConversationReply(ctx, deadReply, "fixture", 0, 1); err != nil {
			t.Fatal(err)
		}
		if _, err := m.plugins.FailPluginSessionCompletion(ctx, deadCompletion, "fixture", 0, 1); err != nil {
			t.Fatal(err)
		}
		for _, group := range []struct{ plugin, id string }{{enabled, "ordered"}, {paused, "paused"}} {
			reply, completion := appendOutboxRows(t, m, group.plugin, group.id, "future")
			if _, err := db.FailPluginConversationReply(ctx, reply, "fixture", outboxRetryBase, outboxMaxAttempts); err != nil {
				t.Fatal(err)
			}
			if _, err := m.plugins.FailPluginSessionCompletion(ctx, completion, "fixture", outboxRetryBase, outboxMaxAttempts); err != nil {
				t.Fatal(err)
			}
		}
		pending, err := m.plugins.AppendPluginSessionCompletion(ctx, enabled, "fixture", identity.PendingReference(), "pending-id", "completion")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := m.plugins.FailPluginSessionCompletion(ctx, pending, "fixture", outboxRetryBase, outboxMaxAttempts); err != nil {
			t.Fatal(err)
		}
		m.conversationOutbox.enqueue = func(state.PluginConversationDelivery) { t.Error("ineligible reply admitted") }
		m.sessionOutbox.enqueue = func(PluginSessionCompletion) { t.Error("ineligible completion admitted") }
		want := time.Now().Add(outboxSafetySweep)
		if r, c := m.conversationOutbox.pump(ctx), m.sessionOutbox.pump(ctx); !r.Equal(want) || !c.Equal(want) {
			t.Fatalf("ineligible deadlines woke a pump early: %s %s, want %s", r, c, want)
		}
		m.sessionOutbox.page = func(context.Context, int64, int, int64) ([]PluginSessionCompletion, error) {
			return nil, errors.New("fixture read error")
		}
		if next := m.sessionOutbox.pump(ctx); !next.Equal(time.Now().Add(outboxRecoveryDelay)) {
			t.Fatalf("state error did not schedule short recovery: %s", next)
		}
	})
}

func TestOutboxPumpAdmitsAllowedRowsOnce(t *testing.T) {
	rows := []pumpRow{{1, "a"}, {2, "b"}, {3, "a"}, {4, "b"}}
	asked := map[string]int{}
	var enqueued []int64
	o := &outbox[pumpRow]{
		page: func(context.Context, int64, int, int64) ([]pumpRow, error) {
			return rows, nil
		},
		row: func(r pumpRow) (int64, string, int64) { return r.id, r.plugin, 0 },
		allowed: func(_ context.Context, plugin string) (bool, error) {
			asked[plugin]++
			return plugin == "a", nil
		},
		enqueue: func(r pumpRow) { enqueued = append(enqueued, r.id) },
	}
	o.pump(t.Context())
	if !slices.Equal(enqueued, []int64{1, 3}) {
		t.Fatalf("enqueued %v, want only plugin a's rows in order", enqueued)
	}
	if asked["a"] != 1 || asked["b"] != 1 {
		t.Fatalf("authorization asked %v, want once per plugin per pass", asked)
	}

	// Rows still in flight are not delivered twice; settled ones are again.
	o.pump(t.Context())
	if len(enqueued) != 2 {
		t.Fatalf("in-flight rows re-enqueued: %v", enqueued)
	}
	o.end(1)
	o.pump(t.Context())
	if len(enqueued) != 3 || enqueued[2] != 1 {
		t.Fatalf("settled row not redelivered: %v", enqueued)
	}
}
