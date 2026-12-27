package state

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
)

func TestSQLHelpers(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()
	ctx := context.Background()

	// withTx rollback on error
	sentinel := errors.New("rollback")
	if err := db.withTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO setting (key, value, updated_at) VALUES ('k1', 'v1', 1)`)
		if err != nil {
			return err
		}
		return sentinel
	}); !errors.Is(err, sentinel) {
		t.Fatalf("withTx err = %v, want %v", err, sentinel)
	}

	exists, err := queryExists(ctx, db.db, `SELECT 1 FROM setting WHERE key = ?`, "k1")
	if err != nil || exists {
		t.Fatalf("queryExists after rollback = (%v, %v), want (false, nil)", exists, err)
	}

	// withTxResult commit
	got, err := withTxResult(ctx, db.db, func(tx *sql.Tx) (string, error) {
		_, err := tx.ExecContext(ctx, `INSERT INTO setting (key, value, updated_at) VALUES ('k1', 'v1', 1)`)
		return "v1", err
	})
	if err != nil || got != "v1" {
		t.Fatalf("withTxResult = (%q, %v), want (v1, nil)", got, err)
	}

	// queryOne / queryExists found and not found
	one, ok, err := queryOne(ctx, db.db, scanScalar[string], `SELECT value FROM setting WHERE key = ?`, "k1")
	if err != nil || !ok || one != "v1" {
		t.Fatalf("queryOne found = (%q, %v, %v), want (v1, true, nil)", one, ok, err)
	}
	one, ok, err = queryOne(ctx, db.db, scanScalar[string], `SELECT value FROM setting WHERE key = ?`, "missing")
	if err != nil || ok || one != "" {
		t.Fatalf("queryOne missing = (%q, %v, %v), want (\"\", false, nil)", one, ok, err)
	}
	exists, err = queryExists(ctx, db.db, `SELECT 1 FROM setting WHERE key = ?`, "k1")
	if err != nil || !exists {
		t.Fatalf("queryExists found = (%v, %v), want (true, nil)", exists, err)
	}

	// queryAll and queryMap
	vals, err := queryAll(ctx, db.db, scanScalar[string], `SELECT value FROM setting WHERE key = ?`, "k1")
	if err != nil || len(vals) != 1 || vals[0] != "v1" {
		t.Fatalf("queryAll = (%v, %v), want ([v1], nil)", vals, err)
	}
	m, err := queryMap(ctx, db.db, func(s rowScanner) (string, string, error) {
		var k, v string
		err := s.Scan(&k, &v)
		return k, v, err
	}, `SELECT key, value FROM setting WHERE key = ?`, "k1")
	if err != nil || m["k1"] != "v1" {
		t.Fatalf("queryMap = (%v, %v), want (map[k1:v1], nil)", m, err)
	}
}
