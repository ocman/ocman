package owned

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/statev2"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

type sidebarNative struct {
	*nativePlatform
	t            *testing.T
	observations map[string]platforms.LiveState
}

func (p *sidebarNative) CachedSessionObservations() map[string]platforms.LiveState {
	if p.observations != nil {
		return p.observations
	}
	return map[string]platforms.LiveState{"native": {Status: "busy"}}
}

func (p *sidebarNative) EnrichStoredSessions(context.Context, []db.Session, map[string]string) error {
	p.t.Fatal("sidebar invoked native enrichment")
	return nil
}
func (p *sidebarNative) Sessions(context.Context, string, int64) ([]db.Session, error) {
	p.t.Fatal("sidebar enumerated native history")
	return nil, nil
}

func TestSidebarDoesNotReadSummariesOrCallNativeBrowsing(t *testing.T) {
	a, p, id := storedFixture(t)
	a.native = &sidebarNative{nativePlatform: p, t: t}
	t.Cleanup(func() {
		if a.sidebarReader != nil {
			_ = a.sidebarReader.Close()
		}
	})
	reader, ok := any(a).(platforms.SidebarReader)
	if !ok {
		t.Fatal("canonical adapter has no compact sidebar read path")
	}
	rows, err := reader.SidebarSessions(context.Background(), platforms.SidebarQuery{})
	if err != nil || len(rows) != 1 || rows[0].ID != id || rows[0].Title != "stored" {
		t.Fatalf("sidebar lost stored metadata: %+v %v", rows, err)
	}
}

func TestSidebarQueryBudgetDoesNotGrowWithHistory(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() { otel.SetTracerProvider(previous); _ = provider.Shutdown(context.Background()) })
	a, _, _ := storedFixture(t)
	source, err := a.SidebarSource(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.sidebarReader.Close() })
	for i := range 50 {
		publish(t, a, db.Session{ID: fmt.Sprintf("other-%d", i), Directory: "/other", Title: "other"})
	}
	second, err := New(t.Context(), &nativePlatform{id: "second", source: "second-source"}, a.store, a.history, a.owner)
	if err != nil {
		t.Fatal(err)
	}
	publish(t, second, db.Session{ID: "second-native", Title: "second", Directory: "/second"})
	secondSource, err := second.SidebarSource(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = second.sidebarReader.Close() })
	// A summary reader would fail immediately. Keep the actual sidebar storage
	// and call chain, but remove the accounting tables it must not depend on.
	conn, err := sql.Open("sqlite", a.history.FilePath())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Exec(`DROP TABLE analytics_fact; DROP TABLE analytics_hour`); err != nil {
		t.Fatal(err)
	}
	exporter.Reset()
	rows, err := a.SidebarSessionsFor(t.Context(), []platforms.SidebarSource{source, secondSource}, platforms.SidebarQuery{Limit: 10})
	if err != nil || len(rows) != 10 {
		t.Fatalf("sidebar page: %d %v", len(rows), err)
	}
	queries := 0
	for _, span := range exporter.GetSpans() {
		if span.Name == "sql.conn.query" {
			queries++
		}
	}
	if queries != 1 {
		t.Fatalf("sidebar used %d SQL queries; want exactly one", queries)
	}
}

func TestSidebarBusyExpiresAndOldGenerationsCannotReviveIt(t *testing.T) {
	a, p, id := storedFixture(t)
	native := &sidebarNative{nativePlatform: p, t: t}
	a.native = native
	worker := &sidebarWorker{adapter: a}
	if err := worker.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer worker.Close(t.Context())
	if err := worker.snapshot(t.Context()); err != nil {
		t.Fatal(err)
	}
	read := func() db.Session {
		t.Helper()
		rows, err := a.SidebarSessions(t.Context(), platforms.SidebarQuery{})
		if err != nil || len(rows) != 1 {
			t.Fatalf("sidebar: %+v %v", rows, err)
		}
		return rows[0]
	}
	if row := read(); row.ID != id || row.Status != db.StatusBusy {
		t.Fatalf("live busy missing: %+v", row)
	}
	native.observations = map[string]platforms.LiveState{"native": {Status: "limited", ResetsAt: 1234}}
	if err := worker.snapshot(t.Context()); err != nil {
		t.Fatal(err)
	}
	if row := read(); row.Status != db.StatusLimited || row.ResetsAt != 1234 {
		t.Fatalf("rate-limit observation lost: %+v", row)
	}
	if err := a.history.ReplaceSidebarObservations(t.Context(), a.observationScope(), a.sidebarGeneration, time.Now().Add(-time.Second).UnixMilli(), map[string]statev2.SidebarObservation{id: {Status: "busy"}}); err != nil {
		t.Fatal(err)
	}
	if row := read(); row.Status == db.StatusBusy || row.LiveConnection {
		t.Fatalf("expired busy survived: %+v", row)
	}
	native.observations = map[string]platforms.LiveState{}
	if err := worker.snapshot(t.Context()); err != nil {
		t.Fatal(err)
	}
	if row := read(); row.Status == db.StatusBusy {
		t.Fatalf("disconnect kept busy: %+v", row)
	}
}

// A live native session the catalogue has not bound yet is given an Ocman ID
// and observed, instead of being skipped until inventory catches up.
func TestSidebarObservesUnboundLiveSessionsUnderNewOcmanIDs(t *testing.T) {
	a, p, _ := storedFixture(t)
	a.native = &sidebarNative{nativePlatform: p, t: t, observations: map[string]platforms.LiveState{"newcomer": {Status: "busy"}}}
	worker := &sidebarWorker{adapter: a}
	if err := worker.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer worker.Close(t.Context())
	if err := worker.snapshot(t.Context()); err != nil {
		t.Fatal(err)
	}
	row, err := a.store.FindBinding(t.Context(), a.binding("newcomer"))
	if err != nil || !sessioncatalog.IsID(row.ID) {
		t.Fatalf("live native session not given an Ocman ID: %+v %v", row, err)
	}
	if observed, ok := worker.observations[row.ID]; !ok || observed.Status != "busy" {
		t.Fatalf("live observation not stored under Ocman ID: %+v", worker.observations)
	}
}

type brokenProbeSidebar struct{ *sidebarNative }

func (p brokenProbeSidebar) SessionIdentityMetadata(ctx context.Context, id string) (*db.Session, error) {
	if id == "broken" {
		return nil, errors.New("probe failed")
	}
	return p.sidebarNative.SessionIdentityMetadata(ctx, id)
}

// A native session the worker cannot resolve is skipped. It must not stop
// the snapshot, or every other session's busy state expires with the lease.
func TestSidebarSkipsUnresolvableNativeSessions(t *testing.T) {
	a, p, id := storedFixture(t)
	a.native = brokenProbeSidebar{&sidebarNative{nativePlatform: p, t: t, observations: map[string]platforms.LiveState{"native": {Status: "busy"}, "broken": {Status: "busy"}}}}
	// A pending creation defers adoption to the native identity probe.
	if _, _, err := a.store.Reserve(t.Context(), sessioncatalog.Reservation{OwnerID: "owner", Platform: "test", Directory: "/repo", Origin: sessioncatalog.User, RequestKey: "pending", PayloadHash: strings.Repeat("a", 64)}); err != nil {
		t.Fatal(err)
	}
	worker := &sidebarWorker{adapter: a}
	if err := worker.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer worker.Close(t.Context())
	if err := worker.snapshot(t.Context()); err != nil {
		t.Fatalf("one unresolvable native stopped the snapshot: %v", err)
	}
	if observed, ok := worker.observations[id]; !ok || observed.Status != "busy" {
		t.Fatalf("resolvable session not observed: %+v", worker.observations)
	}
}

// The worker ticks every 500 ms, but an unchanged event cache must not become
// a committed write per tick. A marker written out of band survives unchanged
// ticks, so the worker did not rewrite the observations.
func TestSidebarSnapshotSkipsUnchangedObservations(t *testing.T) {
	a, p, id := storedFixture(t)
	native := &sidebarNative{nativePlatform: p, t: t, observations: map[string]platforms.LiveState{"native": {Status: "busy"}}}
	a.native = native
	worker := &sidebarWorker{adapter: a}
	if err := worker.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer worker.Close(t.Context())
	if err := worker.snapshot(t.Context()); err != nil {
		t.Fatal(err)
	}
	read := func() db.Session {
		t.Helper()
		rows, err := a.SidebarSessions(t.Context(), platforms.SidebarQuery{})
		if err != nil || len(rows) != 1 {
			t.Fatalf("sidebar: %+v %v", rows, err)
		}
		return rows[0]
	}
	marker := map[string]statev2.SidebarObservation{id: {Status: "limited", ResetsAt: 99}}
	if err := a.history.ReplaceSidebarObservations(t.Context(), a.observationScope(), a.sidebarGeneration, time.Now().Add(time.Minute).UnixMilli(), marker); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if err := worker.snapshot(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if row := read(); row.Status != db.StatusLimited || row.ResetsAt != 99 {
		t.Fatalf("unchanged snapshot rewrote observations: %+v", row)
	}
	native.observations = map[string]platforms.LiveState{"native": {Status: "busy", PendingQuestion: true}}
	if err := worker.snapshot(t.Context()); err != nil {
		t.Fatal(err)
	}
	if row := read(); !row.PendingQuestion || row.ResetsAt != 0 {
		t.Fatalf("changed observations were not written: %+v", row)
	}

	// A due lease is renewed without rewriting unchanged observations.
	marker = map[string]statev2.SidebarObservation{id: {Status: "busy", PendingQuestion: true, ResetsAt: 7}}
	if err := a.history.ReplaceSidebarObservations(t.Context(), a.observationScope(), a.sidebarGeneration, time.Now().Add(-time.Second).UnixMilli(), marker); err != nil {
		t.Fatal(err)
	}
	if row := read(); row.LiveConnection {
		t.Fatalf("expired lease still live: %+v", row)
	}
	if err := worker.snapshot(t.Context()); err != nil {
		t.Fatal(err)
	}
	if row := read(); row.LiveConnection {
		t.Fatalf("fresh lease renewed early: %+v", row)
	}
	worker.leaseUntil = time.Now().Add(sidebarLeaseTTL - sidebarLeaseRenewEvery - time.Second)
	if err := worker.snapshot(t.Context()); err != nil {
		t.Fatal(err)
	}
	if row := read(); !row.LiveConnection || row.ResetsAt != 7 {
		t.Fatalf("lease renewal missing or rewrote observations: %+v", row)
	}

	// Becoming unavailable is written immediately, even with unchanged rows.
	a.native = drainingSidebarNative{native}
	if err := worker.snapshot(t.Context()); err != nil {
		t.Fatal(err)
	}
	if row := read(); row.LiveConnection {
		t.Fatalf("unavailable source kept its lease: %+v", row)
	}
}

type drainingSidebarNative struct{ *sidebarNative }

func (drainingSidebarNative) CachedSessionAvailable() bool { return false }

func TestSidebarBubblesNativePromptsButNotApplicationLinks(t *testing.T) {
	a, p, id := storedFixture(t)
	publish(t, a, db.Session{ID: "child", ParentID: "native", Directory: "/stored", Title: "child"})
	native := &sidebarNative{nativePlatform: p, t: t, observations: map[string]platforms.LiveState{"native": {Status: "busy"}, "child": {Status: "busy", PendingPermission: true}}}
	a.native = native
	worker := &sidebarWorker{adapter: a}
	if err := worker.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer worker.Close(t.Context())
	if err := worker.snapshot(t.Context()); err != nil {
		t.Fatal(err)
	}
	rows, err := a.SidebarSessions(t.Context(), platforms.SidebarQuery{Since: 100})
	if err != nil || len(rows) != 1 || rows[0].ID != id || !rows[0].PendingPermission || rows[0].Status != db.StatusWaiting {
		t.Fatalf("native prompt not bubbled: %+v %v", rows, err)
	}
	detail, err := a.Session(t.Context(), id, 30, 0)
	if err != nil || !detail.Session.PendingPermission || detail.Session.Status != db.StatusWaiting {
		t.Fatalf("conversation lost native child prompt: %+v %v", detail, err)
	}
	linked, _, err := a.store.Reserve(t.Context(), sessioncatalog.Reservation{OwnerID: a.owner, Platform: a.source.Platform,
		Directory: "/stored", ParentID: id, Origin: sessioncatalog.User, RequestKey: "application-child", PayloadHash: strings.Repeat("a", 64)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.store.Bind(t.Context(), linked.ID, a.binding("linked")); err != nil {
		t.Fatal(err)
	}
	publish(t, a, db.Session{ID: "linked", Directory: "/stored", Title: "application child"})
	native.observations = map[string]platforms.LiveState{"native": {Status: "busy"}, "linked": {Status: "busy", PendingPermission: true}}
	detail, err = a.Session(t.Context(), id, 30, 0)
	if err != nil || detail.Session.PendingPermission || detail.Session.Status != db.StatusBusy {
		t.Fatalf("conversation borrowed application child prompt: %+v %v", detail, err)
	}
	if err := worker.snapshot(t.Context()); err != nil {
		t.Fatal(err)
	}
	rows, err = a.SidebarSessions(t.Context(), platforms.SidebarQuery{})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.ID == id && (row.PendingPermission || row.Status != db.StatusBusy) {
			t.Fatalf("application link borrowed prompt authority: %+v", row)
		}
	}
}
