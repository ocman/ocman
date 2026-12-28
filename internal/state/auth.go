package state

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// AuthSecret returns the persisted secret, or nil if none has been
// stored yet. The key that signs auth cookies is derived from it and
// an epoch that changes with the password, so logins survive restarts up to the
// cookie TTL. It
// also protects the stored remote tokens.
func (d *DB) AuthSecret(ctx context.Context) ([]byte, error) {
	var key []byte
	err := d.db.QueryRowContext(ctx, `SELECT hmac_key FROM auth_secret WHERE id = 1`).Scan(&key)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading auth_secret: %w", err)
	}
	return key, nil
}

// SetAuthSecret overwrites the persisted secret. Replacing an existing
// one ends every login and makes stored remote tokens unreadable, so it
// is not a way to log clients out: changing the password does that.
func (d *DB) SetAuthSecret(ctx context.Context, key []byte) error {
	_, err := d.db.ExecContext(ctx, `
		INSERT INTO auth_secret (id, hmac_key, created_at)
		VALUES (1, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			hmac_key = excluded.hmac_key,
			created_at = excluded.created_at
	`, key, time.Now().UnixMilli())
	if err != nil {
		return fmt.Errorf("writing auth_secret: %w", err)
	}
	return nil
}
