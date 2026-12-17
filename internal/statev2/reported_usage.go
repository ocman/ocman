package statev2

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/ocman/ocman/internal/sessionusage"
)

const reportedUsageSchema = `
CREATE TABLE IF NOT EXISTS reported_usage (
 instance_id TEXT NOT NULL REFERENCES instance(id),
 native_id TEXT NOT NULL CHECK(native_id <> ''),
 used INTEGER NOT NULL CHECK(used >= 0), size INTEGER NOT NULL CHECK(size > 0),
 amount REAL, currency TEXT, observed_at INTEGER NOT NULL,
 PRIMARY KEY(instance_id, native_id)
) WITHOUT ROWID;`

// RecordReportedUsage retains the newest context and the last provided cost.
// A replay or a context-only update must not erase a cumulative total.
func (d *DB) RecordReportedUsage(ctx context.Context, instanceID, sessionID string, u sessionusage.ReportedUsage) error {
	if sessionID == "" || !u.Valid() {
		return fmt.Errorf("invalid reported session usage")
	}
	var amount, currency any
	if u.Cost != nil {
		amount, currency = u.Cost.Amount, u.Cost.Currency
	}
	_, err := d.db.ExecContext(ctx, `INSERT INTO session_usage_report VALUES(?,?,?,?,?,?,?)
 ON CONFLICT(instance_id,session_id) DO UPDATE SET used=excluded.used,size=excluded.size,
 amount=COALESCE(excluded.amount,session_usage_report.amount),currency=COALESCE(excluded.currency,session_usage_report.currency),
 observed_at=excluded.observed_at WHERE excluded.observed_at>session_usage_report.observed_at`,
		instanceID, sessionID, u.Used, u.Size, amount, currency, u.ObservedAt)
	return err
}

func (d *DB) ReportedUsage(ctx context.Context, instanceID, sessionID string) (*sessionusage.ReportedUsage, error) {
	var u sessionusage.ReportedUsage
	var amount sql.NullFloat64
	var currency sql.NullString
	err := d.reader().QueryRowContext(ctx, `SELECT used,size,amount,currency,observed_at FROM session_usage_report
 WHERE instance_id=? AND session_id=?`, instanceID, sessionID).Scan(&u.Used, &u.Size, &amount, &currency, &u.ObservedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if amount.Valid && currency.Valid {
		u.Cost = &sessionusage.ReportedCost{Amount: amount.Float64, Currency: currency.String}
	}
	return &u, nil
}
