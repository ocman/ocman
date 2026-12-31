package platformconnections

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/google/uuid"
)

// ErrSetupStale rejects a pending receipt that no longer matches the owner's
// current configuration policy, such as a moved Antigravity store.
var ErrSetupStale = fmt.Errorf("%w: the owner's configuration changed after setup started; restart setup", ErrInvalid)

// Reservation pins the owner's configuration choice through setup retries and
// restart. It is not an account observation or execution authorization.
type Reservation struct {
	ID, ConnectionID, Kind, Configuration, Directory, Status string
	Specific, DefaultLogin                                   bool
}

// Reserve records owner-resolved metadata before setup can create a directory.
// Pending reservations consume capacity, just like nonremoved connections.
func (s *Store) Reserve(ctx context.Context, kind, configuration, directory string) (Reservation, error) {
	return s.ReserveWithPolicy(ctx, kind, configuration, directory, false, false)
}

func (s *Store) ReserveWithPolicy(ctx context.Context, kind, configuration, directory string, specific, defaultLogin bool) (Reservation, error) {
	input, err := s.validate(Input{Kind: kind, Name: "setup", Configuration: configuration, Directory: directory}, false)
	if err != nil {
		return Reservation{}, err
	}
	r := Reservation{ID: "stp_" + uuid.NewString(), ConnectionID: "cnx_" + uuid.NewString(),
		Kind: input.Kind, Configuration: input.Configuration, Directory: input.Directory, Status: "pending", Specific: specific, DefaultLogin: defaultLogin}
	result, err := s.db.ExecContext(ctx, `INSERT INTO platform_connection_setup(id,connection_id,kind,configuration,directory,specific,default_login)
		SELECT ?,?,?,?,?,?,? WHERE EXISTS(SELECT 1 FROM platform_connection_collection WHERE id=1)
		AND (SELECT count(*) FROM platform_connection WHERE removed=0)
		+ (SELECT count(*) FROM platform_connection_setup WHERE status='pending')<?`, r.ID, r.ConnectionID, r.Kind, r.Configuration, r.Directory, r.Specific, r.DefaultLogin, maxConnections)
	if err != nil {
		return Reservation{}, err
	}
	if n, err := result.RowsAffected(); err != nil || n != 0 {
		return r, err
	}
	return Reservation{}, s.capacityError(ctx)
}

func reservation(row interface{ Scan(...any) error }) (Reservation, error) {
	var r Reservation
	err := row.Scan(&r.ID, &r.ConnectionID, &r.Kind, &r.Configuration, &r.Directory, &r.Status, &r.Specific, &r.DefaultLogin)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return r, err
}

const reservationColumns = `id,connection_id,kind,configuration,directory,status,specific,default_login`

func (s *Store) Reservation(ctx context.Context, id string) (Reservation, error) {
	return reservation(s.db.QueryRowContext(ctx, `SELECT `+reservationColumns+` FROM platform_connection_setup WHERE id=?`, id))
}

// CancelReservation releases capacity but keeps the receipt and configuration.
// Even an unfinished login may have written credentials. Never delete its files.
// A saved receipt cannot be canceled to detach a connection without draining it.
func (s *Store) CancelReservation(ctx context.Context, id string) error {
	return affected(s.db.ExecContext(ctx, `UPDATE platform_connection_setup SET status='canceled' WHERE id=? AND status!='saved'`, id))
}

// SaveReservation consumes only owner-pinned metadata. Browser observations,
// paths and platform choices are not accepted at Save time. Enabled is intent;
// the owner must still check readiness before executing through the connection.
// A repeated Save returns the current connection without rewriting it.
func (s *Store) SaveReservation(ctx context.Context, id, name string, enabled bool) (Connection, error) {
	name, err := validateName(name)
	if err != nil {
		return Connection{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Connection{}, err
	}
	defer func() { _ = tx.Rollback() }()
	// Acquire the write lock before reading, also across separate DB handles.
	if err := affected(tx.ExecContext(ctx, `UPDATE platform_connection_setup SET status=status WHERE id=?`, id)); err != nil {
		return Connection{}, err
	}
	r, err := reservation(tx.QueryRowContext(ctx, `SELECT `+reservationColumns+` FROM platform_connection_setup WHERE id=?`, id))
	if err != nil {
		return Connection{}, err
	}
	if r.Status == "canceled" {
		return Connection{}, ErrUnavailable
	}
	if r.Status == "saved" {
		c, err := scan(tx.QueryRowContext(ctx, `SELECT `+columns+` FROM platform_connection WHERE id=?`, r.ConnectionID))
		if err == nil && c.Removed {
			err = ErrUnavailable
		}
		return c, err
	}
	// The receipt was valid when reserved, but owner policy may have changed
	// since, including across restart. Never persist an obsolete path.
	if _, err := s.validate(Input{Kind: r.Kind, Name: name, Configuration: r.Configuration, Directory: r.Directory}, false); err != nil {
		return Connection{}, ErrSetupStale
	}
	c := Connection{ID: r.ConnectionID, Kind: r.Kind, Name: name, Configuration: r.Configuration, Directory: r.Directory, Enabled: enabled, DefaultLogin: r.DefaultLogin}
	nativeDirectory, err := canonicalConfiguration(c.Kind, c.Directory)
	if err != nil {
		return Connection{}, err
	}
	if restored, ok, err := restoreMachineSignIn(ctx, tx, r, nativeDirectory, name, enabled); err != nil || ok {
		if err != nil {
			return Connection{}, err
		}
		if err := selectInitialDefault(ctx, tx, restored.ID); err != nil {
			return Connection{}, err
		}
		return restored, tx.Commit()
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO platform_connection(id,kind,name,configuration,directory,enabled,native_directory,default_login)
		VALUES(?,?,?,?,?,?,?,?)`, c.ID, c.Kind, c.Name, c.Configuration, c.Directory, c.Enabled, nativeDirectory, c.DefaultLogin); err != nil {
		return Connection{}, configurationWriteError(err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE platform_connection_setup SET status='saved' WHERE id=?`, id); err != nil {
		return Connection{}, err
	}
	// Select the first enabled account atomically, preserving even a disabled
	// or removed default rather than silently switching accounts.
	if err := selectInitialDefault(ctx, tx, c.ID); err != nil {
		return Connection{}, err
	}
	if err := tx.Commit(); err != nil {
		return Connection{}, err
	}
	return c, nil
}

// restoreMachineSignIn re-adds a removed Antigravity, Grok, Junie, Kiro or GitHub Copilot
// connection under its retained identity. All always use the machine's own sign-in, so the
// owner's native store is always the same history source; a new identity could never bind
// that source. Ocman's private execution runtime is owner-wide too, so the
// identity survives a moved native store and adopts the current path. The
// receipt adopts the retained ID so retries return it, and a superseded
// receipt takes the unused one.
func restoreMachineSignIn(ctx context.Context, tx *sql.Tx, r Reservation, nativeDirectory, name string, enabled bool) (Connection, bool, error) {
	if r.Kind != "antigravity" && r.Kind != "grok" && r.Kind != "junie" && r.Kind != "kiro" && r.Kind != "copilot" {
		return Connection{}, false, nil
	}
	c, err := scan(tx.QueryRowContext(ctx, `SELECT `+columns+` FROM platform_connection WHERE kind=? AND removed=1`, r.Kind))
	if errors.Is(err, ErrNotFound) {
		return Connection{}, false, nil
	}
	if err != nil {
		return Connection{}, false, err
	}
	for _, update := range []struct {
		query string
		args  []any
	}{
		{`UPDATE platform_connection_setup SET connection_id=id WHERE id=?`, []any{r.ID}},
		{`UPDATE platform_connection_setup SET connection_id=? WHERE connection_id=?`, []any{r.ConnectionID, c.ID}},
		{`UPDATE platform_connection_setup SET connection_id=?,status='saved' WHERE id=?`, []any{c.ID, r.ID}},
	} {
		if _, err := tx.ExecContext(ctx, update.query, update.args...); err != nil {
			return Connection{}, false, err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE platform_connection SET removed=0,enabled=?,name=?,directory=?,native_directory=? WHERE id=?`,
		enabled, name, r.Directory, nativeDirectory, c.ID); err != nil {
		return Connection{}, false, err
	}
	c.Name, c.Enabled, c.Removed, c.Directory = name, enabled, false, r.Directory
	return c, true, nil
}
