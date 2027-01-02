package server

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/conversationingest"
	"github.com/ocman/ocman/internal/platforms"
	opencodeplatform "github.com/ocman/ocman/internal/platforms/opencode/provider"
	"github.com/ocman/ocman/internal/pluginsmod"
	"github.com/ocman/ocman/internal/statev2"
)

// seedSettledPluginSessions links count old sessions through the real OpenCode
// database, catalogue and stored history. One in 36 ended in an abort without
// text, so it has no receipt, as on a real installation.
func seedSettledPluginSessions(b *testing.B, count int) *Server {
	b.Helper()
	srv, raw := testServerWithRawDB(b)
	defer raw.Close()
	ctx := b.Context()
	old := time.Now().Add(-72 * time.Hour).UnixMilli()
	tx, err := raw.Begin()
	if err != nil {
		b.Fatal(err)
	}
	exec := func(query string, args ...any) {
		if _, err := tx.Exec(query, args...); err != nil {
			b.Fatal(err)
		}
	}
	exec(`CREATE INDEX message_session ON message(session_id,time_created,id)`)
	exec(`CREATE INDEX part_message ON part(message_id)`)
	exec(`CREATE INDEX part_session ON part(session_id)`)
	for i := range count {
		id := fmt.Sprintf("ses_%05d", i)
		exec(`INSERT INTO session (id,title,directory,time_created,time_updated) VALUES (?,?,'/repo',?,?)`, id, id, old, old+20)
		for n := range 10 {
			role, text := "user", "prompt"
			if n%2 == 1 {
				role, text = "assistant", "answer"
			}
			data := fmt.Sprintf(`{"role":%q,"finish":"stop","time":{"created":%d,"completed":%d}}`, role, old+int64(n), old+int64(n))
			if n%2 == 1 && i%36 == 0 {
				text = ""
				data = fmt.Sprintf(`{"role":"assistant","error":{"name":"MessageAbortedError"},"time":{"created":%d}}`, old+int64(n))
			}
			message := fmt.Sprintf("%s-m%d", id, n)
			exec(`INSERT INTO message (id,session_id,time_created,data) VALUES (?,?,?,?)`, message, id, old+int64(n), data)
			if text != "" {
				exec(`INSERT INTO part (id,message_id,session_id,time_created,data) VALUES (?,?,?,?,?)`, message+"-p", message, id, old+int64(n), fmt.Sprintf(`{"type":"text","text":%q}`, text))
			}
		}
	}
	if err := tx.Commit(); err != nil {
		b.Fatal(err)
	}
	stored, _ := testHistories.Load(srv)
	history := stored.(*statev2.DB)
	srv.historyAnalytics.Store = history
	adapter, _ := srv.registry.Get(opencodeplatform.PlatformID)
	reader := adapter.(platforms.HistoryReader)
	identity, err := reader.HistoryIdentity(ctx)
	if err != nil {
		b.Fatal(err)
	}
	instance := statev2.SourceInstanceID("owner", identity.Platform, identity.SourceKey)
	if err := history.RegisterInstance(ctx, statev2.Instance{ID: instance, OwnerID: "owner", Platform: identity.Platform, SourceKey: identity.SourceKey}); err != nil {
		b.Fatal(err)
	}
	entries, err := reader.HistoryInventory(ctx)
	if err != nil || len(entries) != count {
		b.Fatalf("inventory = %d, %v", len(entries), err)
	}
	store := pluginsmod.NewStore(srv.stateDB)
	for _, entry := range entries {
		snapshot, err := reader.HistorySnapshot(ctx, entry.ID)
		if err != nil {
			b.Fatal(err)
		}
		batch, _, err := conversationingest.Normalize(statev2.Key{InstanceID: instance, SessionID: entry.ID}, snapshot)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := history.Commit(ctx, batch); err != nil {
			b.Fatal(err)
		}
		if err := store.LinkPluginSession(ctx, "opencode", entry.ID, "org.example.bench"); err != nil {
			b.Fatal(err)
		}
		if last := snapshot.Messages[len(snapshot.Messages)-1]; strings.Contains(string(last.Data), `"finish"`) {
			ref, err := adapter.(platforms.PluginSessionCompatibility).PluginSessionReference(ctx, entry.ID)
			if err != nil {
				b.Fatal(err)
			}
			if _, err := store.AppendPluginSessionCompletion(ctx, "org.example.bench", "opencode", entry.ID, ref+":"+last.ID, "answer"); err != nil {
				b.Fatal(err)
			}
		}
	}
	if _, err := srv.stateDB.SQL().Exec(`UPDATE plugin_session SET created_at=?`, old); err != nil {
		b.Fatal(err)
	}
	if _, err := srv.stateDB.SQL().Exec(`UPDATE plugin_session_outbox SET status='done',created_at=?,updated_at=?`, old, old); err != nil {
		b.Fatal(err)
	}
	var receipts int
	if err := srv.stateDB.SQL().QueryRow(`SELECT COUNT(*) FROM plugin_session_outbox`).Scan(&receipts); err != nil || receipts != count-(count+35)/36 {
		b.Fatalf("receipts = %d, %v", receipts, err)
	}
	b.Cleanup(func() {
		// The sweep must not have found anything owed: that would mean the
		// fixture's receipts do not match the real receipt keys.
		var after int
		if err := srv.stateDB.SQL().QueryRow(`SELECT COUNT(*) FROM plugin_session_outbox`).Scan(&after); err != nil || after != receipts {
			b.Errorf("receipts after the sweeps = %d, want %d (%v)", after, receipts, err)
		}
	})
	return srv
}

// BenchmarkPluginSessionStartupSweep is the full sweep after a restart.
func BenchmarkPluginSessionStartupSweep(b *testing.B) {
	srv := seedSettledPluginSessions(b, 15_000)
	sweep := func() {
		srv.pluginsMod = lazy[*pluginsmod.Module]{}
		srv.pluginsModule().ReconcileSessionCompletions(b.Context())
	}
	sweep() // the first start after an upgrade may have to prove every session
	b.ReportAllocs()
	for b.Loop() {
		sweep()
	}
}
