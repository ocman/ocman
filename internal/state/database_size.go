package state

import (
	"context"
	"database/sql"
	"fmt"
)

type DatabaseSizeSample struct {
	Database  string `json:"database"`
	SampledAt int64  `json:"sampledAt"`
	SizeBytes int64  `json:"sizeBytes"`
}

func (d *DB) RecordDatabaseSizeSamples(ctx context.Context, samples []DatabaseSizeSample) error {
	return d.withTx(ctx, func(tx *sql.Tx) error {
		for _, sample := range samples {
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO database_size_sample (database, sampled_at, size_bytes)
				VALUES (?, ?, ?)
				ON CONFLICT(database, sampled_at) DO UPDATE SET size_bytes = excluded.size_bytes
			`, sample.Database, sample.SampledAt, sample.SizeBytes); err != nil {
				return fmt.Errorf("recording %s database size: %w", sample.Database, err)
			}
		}
		return nil
	})
}

func (d *DB) DatabaseSizeSamples(ctx context.Context, since int64) ([]DatabaseSizeSample, error) {
	samples, err := queryAll(ctx, d.reader(), func(s rowScanner) (DatabaseSizeSample, error) {
		var sample DatabaseSizeSample
		err := s.Scan(&sample.Database, &sample.SampledAt, &sample.SizeBytes)
		return sample, err
	}, `SELECT database, sampled_at, size_bytes FROM database_size_sample WHERE sampled_at >= ? ORDER BY sampled_at, database`, since)
	if err != nil {
		return nil, fmt.Errorf("listing database size samples: %w", err)
	}
	return samples, nil
}
