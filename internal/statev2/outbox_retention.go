package statev2

import "context"

// outboxRetentionSchema appends the second index on change_outbox. It serves
// the owner reader (per-instance watermark seeks, see projectVersionQuery)
// and the retention probe (per-instance top-row seeks). The AUTOINCREMENT
// sequence PK only ever served the append and the global MAX.
const outboxRetentionSchema = `CREATE INDEX IF NOT EXISTS change_outbox_instance ON change_outbox(instance_id, sequence)`

const (
	// outboxPruneBatch bounds rows removed by one DELETE so no retention
	// statement holds the single writer connection for long.
	outboxPruneBatch = 5000
	// outboxPruneBatches bounds statements per scheduled pass; a larger
	// backlog continues on the next pass.
	outboxPruneBatches = 4
)

// PruneChangeOutbox deletes outbox rows that no consumer can still observe.
//
// Safety invariant: ProjectVersion for any owner must be unchanged by
// pruning - either still the same value, or a still-correct higher one after
// a new commit advanced it. Consumers:
//
//   - The projects cache never stores the version it was refreshed at, so a
//     loaded row is always revalidated against the current ProjectVersion
//     (server loadProjectsIndexCache marks it dirty). Its trusted value is
//     therefore today's per-owner maximum, which must stay stable while the
//     cache rests. Missing cache rows and owners without outbox rows (whose
//     version is 0) cannot go stale from deletion and constrain nothing.
//   - internal/db validates each history snapshot against the global
//     MAX(sequence) of the outbox and keys its dashboard cache by it.
//
// Both hold by construction: a row is prunable only while its own instance
// still has a strictly higher outbox row, so the newest row per instance -
// and with it every per-owner maximum and the global maximum - is never
// removed, whatever the interleaving across owners. Rows of an instance with
// a single row (or an empty outbox, horizon undefined/0) are never deleted.
func (d *DB) PruneChangeOutbox(ctx context.Context) (int64, error) {
	return d.pruneChangeOutbox(ctx, outboxPruneBatch, outboxPruneBatches)
}

func (d *DB) pruneChangeOutbox(ctx context.Context, batch, maxBatches int) (int64, error) {
	var deleted int64
	for pass := 0; pass < maxBatches; pass++ {
		if stats := d.db.Stats(); stats.InUse != 0 {
			break // give the writer to ingestion already in flight
		}
		// Oldest prunable rows first; the per-row probe finds the instance's
		// top row through change_outbox_instance in one seek. A statement
		// visits at most its budget plus one surviving top row per instance,
		// so backlog depth bounds passes, not any single statement's work.
		res, err := d.db.ExecContext(ctx, `DELETE FROM change_outbox WHERE sequence IN (SELECT sequence FROM (
			SELECT c.sequence FROM change_outbox c
			WHERE c.sequence < (SELECT MAX(x.sequence) FROM change_outbox x WHERE x.instance_id=c.instance_id)
			ORDER BY c.sequence LIMIT ?))`, batch)
		if err != nil {
			return deleted, err
		}
		count, err := res.RowsAffected()
		if err != nil {
			return deleted, err
		}
		deleted += count
		if count < int64(batch) {
			break // this pass drained the prunable backlog
		}
	}
	return deleted, nil
}
