package state

import (
	"database/sql"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func stateQueryPlan(t *testing.T, db *sql.DB, query string, args ...any) string {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+query, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var details []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		details = append(details, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(details, "\n")
}

func TestListPluginsReadsRegistrationsInOneQuery(t *testing.T) {
	exporter := recordStateSQL(t)
	d, desc, instances := pluginFixture(t)
	for i := range 3 {
		desc.ID = fmt.Sprintf("io.ocman.test%d", i)
		requirePluginOK(t, d.DiscoverPlugin(t.Context(), desc, "/bin/plugin", strings.Repeat("a", 64), instances))
	}
	requirePluginOK(t, d.SetPluginConfiguration(t.Context(), desc.ID, nil, map[string]string{"token": "do-not-leak"}))
	requirePluginOK(t, d.MarkPluginConfigurationWorking(t.Context(), desc.ID))
	requirePluginOK(t, d.SetPluginHealth(t.Context(), desc.ID, PluginHealth{Status: "unhealthy", LastError: "failed do-not-leak"}))
	requirePluginOK(t, d.RemovePlugin(t.Context(), desc.ID))
	want := map[string]PluginRegistration{}
	for _, id := range []string{"io.ocman.test", "io.ocman.test0", "io.ocman.test1", "io.ocman.test2"} {
		p, err := d.GetPlugin(t.Context(), id)
		requirePluginOK(t, err)
		want[id] = p
	}
	exporter.Reset()
	plugins, err := d.ListPlugins(t.Context())
	if err != nil || len(plugins) != 4 {
		t.Fatalf("plugins = %v, %v", plugins, err)
	}
	queries := 0
	for _, span := range exporter.GetSpans() {
		if span.Name == "sql.conn.query" {
			queries++
		}
	}
	if queries != 1 {
		t.Fatalf("listing four registrations made %d queries, want one", queries)
	}
	for _, p := range plugins {
		if !reflect.DeepEqual(p, want[p.Description.ID]) {
			t.Errorf("batch decoding changed registration: %+v", p)
		}
		if strings.Contains(p.Health.LastError, "do-not-leak") {
			t.Fatal("batch listing leaked a secret")
		}
	}
}
