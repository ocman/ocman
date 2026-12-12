package state

import (
	"context"
	"database/sql"
	"errors"
)

// Shared by *sql.DB and *sql.Tx, so reads can join a caller's transaction.
type rowQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

type rowsQuerier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

type rowScanner interface{ Scan(...any) error }

func scanScalar[T any](s rowScanner) (T, error) {
	var v T
	err := s.Scan(&v)
	return v, err
}

// withTx runs fn inside a transaction on d.db and commits if fn returns nil.
func (d *DB) withTx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// withTxResult runs fn inside a transaction on db and commits if fn returns nil.
func withTxResult[T any](ctx context.Context, db *sql.DB, fn func(*sql.Tx) (T, error)) (T, error) {
	var zero T
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return zero, err
	}
	defer func() { _ = tx.Rollback() }()
	val, err := fn(tx)
	if err != nil {
		return zero, err
	}
	if err := tx.Commit(); err != nil {
		return zero, err
	}
	return val, nil
}

// queryAll runs query against q and scans every row into a slice.
func queryAll[T any](ctx context.Context, q rowsQuerier, scan func(rowScanner) (T, error), query string, args ...any) ([]T, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []T
	for rows.Next() {
		item, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// queryMap runs query against q and scans every row into a key/value map.
func queryMap[K comparable, V any](ctx context.Context, q rowsQuerier, scan func(rowScanner) (K, V, error), query string, args ...any) (map[K]V, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[K]V)
	for rows.Next() {
		k, v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out[k] = v
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// queryOne runs a single-row query against q, returning (zero, false, nil) on sql.ErrNoRows.
func queryOne[T any](ctx context.Context, q rowQuerier, scan func(rowScanner) (T, error), query string, args ...any) (T, bool, error) {
	var zero T
	item, err := scan(q.QueryRowContext(ctx, query, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return zero, false, nil
	}
	if err != nil {
		return zero, false, err
	}
	return item, true, nil
}

// queryOnePtr runs a single-row query against q, returning (nil, nil) on sql.ErrNoRows.
func queryOnePtr[T any](ctx context.Context, q rowQuerier, scan func(rowScanner) (T, error), query string, args ...any) (*T, error) {
	item, ok, err := queryOne(ctx, q, scan, query, args...)
	if err != nil || !ok {
		return nil, err
	}
	return &item, nil
}

// queryExists reports whether query returns at least one row (SELECT 1 ...).
func queryExists(ctx context.Context, q rowQuerier, query string, args ...any) (bool, error) {
	_, ok, err := queryOne(ctx, q, scanScalar[int], query, args...)
	return ok, err
}
