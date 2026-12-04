package statev2

import (
	"strings"
	"testing"
)

// TestProjectVersionSeeksOutboxInstanceIndex locks the owner reader's plan:
// per-instance maxima must seek the change_outbox (instance_id, sequence)
// index, one seek per owned instance. A table scan or a temporary sorter
// made the watermark grow with every interleaved owner's traffic.
func TestProjectVersionSeeksOutboxInstanceIndex(t *testing.T) {
	d := openTestDB(t)
	const query = projectVersionQuery
	rows, err := d.db.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+query, "owner")
	if err != nil {
		t.Fatal(err)
	}
	var plan []string
	ownerSeek, outboxSeek := false, false
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
		if strings.Contains(detail, "SEARCH i ") && strings.Contains(detail, "owner_id=?") {
			ownerSeek = true
		}
		if strings.Contains(detail, "INDEX change_outbox_instance (instance_id=?)") {
			outboxSeek = true
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Join(plan, "\n")
	if !ownerSeek || !outboxSeek {
		t.Fatalf("project version watermark does not seek both indexes:\n%s", text)
	}
	if strings.Contains(text, "SCAN c") || strings.Contains(text, "TEMP B-TREE") {
		t.Fatalf("project version watermark still visits history-sized work:\n%s", text)
	}
}
