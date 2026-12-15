package platformconnections

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/google/uuid"
	"github.com/ocman/ocman/internal/platforms/identity"
	"github.com/ocman/ocman/internal/state"
)

var (
	ErrUninitialized = errors.New("platform connection collection is not initialized")
	ErrNotFound      = errors.New("platform connection not found")
	ErrUnavailable   = errors.New("platform connection is disabled or removed")
	ErrInvalid       = errors.New("invalid platform connection")
	ErrLimit         = errors.New("platform connection limit reached")
)

const maxConnections = 64

// Connection separates account identity from the platform kind and display name.
// LegacyKind maps old platform-keyed references without changing source/session IDs.
// Directory is immutable, owner-resolved configuration metadata, not a login grant.
// An empty directory is allowed only for unbound migrated legacy configurations.
type Connection struct {
	ID, Kind, Name, Configuration, Directory string
	Enabled, Removed                         bool
	LegacyKind                               string
	DefaultLogin                             bool
}

type Input struct {
	Kind, Name, Configuration, Directory string
	Enabled                              bool
}

type Collection struct {
	Initialized, OnboardingComplete bool
	DefaultID                       string
	Connections                     []Connection
}

type Store struct {
	db   *sql.DB
	read *sql.DB
	// antigravityDirectory is the owner's native Antigravity store. agy cannot
	// pin an account, so a connection may only reuse that existing sign-in.
	antigravityDirectory string
}

func New(db *state.DB) *Store { return &Store{db: db.SQL(), read: db.ReadOnlySQL()} }

// WithAntigravityDirectory accepts Antigravity connections for the owner's
// native data directory. Without it, every Antigravity configuration fails closed.
func (s *Store) WithAntigravityDirectory(directory string) *Store {
	s.antigravityDirectory = directory
	return s
}

const columns = `id,kind,name,configuration,directory,enabled,removed,COALESCE(legacy_kind,''),default_login`

func scan(row interface{ Scan(...any) error }) (Connection, error) {
	var c Connection
	err := row.Scan(&c.ID, &c.Kind, &c.Name, &c.Configuration, &c.Directory, &c.Enabled, &c.Removed, &c.LegacyKind, &c.DefaultLogin)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return c, err
}

// Get includes tombstones so retained references never resolve to a sibling.
func (s *Store) Get(ctx context.Context, id string) (Connection, error) {
	return scan(s.read.QueryRowContext(ctx, `SELECT `+columns+` FROM platform_connection WHERE id=?`, id))
}

// Read distinguishes an absent collection from an intentionally empty one.
// Its metadata and active rows come from one consistent snapshot.
func (s *Store) Read(ctx context.Context) (Collection, error) {
	result := Collection{Connections: []Connection{}}
	tx, err := s.read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return result, err
	}
	defer func() { _ = tx.Rollback() }()
	err = tx.QueryRowContext(ctx, `SELECT onboarding_complete,COALESCE(default_id,'') FROM platform_connection_collection WHERE id=1`).Scan(&result.OnboardingComplete, &result.DefaultID)
	if errors.Is(err, sql.ErrNoRows) {
		return result, nil
	}
	if err != nil {
		return result, err
	}
	result.Initialized = true
	rows, err := tx.QueryContext(ctx, `SELECT `+columns+` FROM platform_connection WHERE removed=0 ORDER BY rowid`)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		c, err := scan(rows)
		if err != nil {
			return result, err
		}
		result.Connections = append(result.Connections, c)
	}
	return result, rows.Err()
}

// Legacy returns the original mapping even after removal. New connections can
// never acquire that mapping, including when they share its kind or name.
func (s *Store) Legacy(ctx context.Context, kind string) (Connection, error) {
	return scan(s.read.QueryRowContext(ctx, `SELECT `+columns+` FROM platform_connection WHERE legacy_kind=?`, kind))
}

func (s *Store) validate(input Input, allowUnbound bool) (Input, error) {
	switch input.Kind {
	case identity.OpenCode, "claudecode", "codex", "antigravity":
	default:
		return input, fmt.Errorf("%w: unknown kind", ErrInvalid)
	}
	var err error
	input.Name, err = validateName(input.Name)
	if err != nil {
		return input, err
	}
	if input.Configuration != "existing" && input.Configuration != "isolated" {
		return input, fmt.Errorf("%w: unknown configuration mode", ErrInvalid)
	}
	if input.Kind == "antigravity" {
		if input.Configuration != "existing" {
			return input, fmt.Errorf("%w: Antigravity uses the machine's current agy sign-in and cannot use a separate account", ErrInvalid)
		}
		if !filepath.IsAbs(s.antigravityDirectory) || filepath.Clean(input.Directory) != filepath.Clean(s.antigravityDirectory) {
			return input, fmt.Errorf("%w: Antigravity must use the owner's native data directory", ErrInvalid)
		}
	}
	if allowUnbound && input.Directory == "" {
		return input, nil
	}
	if !filepath.IsAbs(input.Directory) || strings.ContainsFunc(input.Directory, unicode.IsControl) {
		return input, fmt.Errorf("%w: configuration directory must be an owner-local absolute path", ErrInvalid)
	}
	input.Directory = filepath.Clean(input.Directory)
	return input, nil
}

func validateName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 160 || strings.ContainsFunc(name, unicode.IsControl) {
		return "", fmt.Errorf("%w: name must contain 1 to 160 bytes without control characters", ErrInvalid)
	}
	return name, nil
}

// Create stores an owner-prepared configuration. No filesystem or credential
// operation happens here. Setup reservations and readiness belong to the owner.
func (s *Store) Create(ctx context.Context, input Input) (Connection, error) {
	input, err := s.validate(input, false)
	if err != nil {
		return Connection{}, err
	}
	c := Connection{ID: "cnx_" + uuid.NewString(), Kind: input.Kind, Name: input.Name,
		Configuration: input.Configuration, Directory: input.Directory, Enabled: input.Enabled}
	nativeDirectory, err := canonicalConfiguration(c.Kind, c.Directory)
	if err != nil {
		return Connection{}, err
	}
	result, err := s.db.ExecContext(ctx, `INSERT INTO platform_connection(id,kind,name,configuration,directory,enabled,native_directory)
		SELECT ?,?,?,?,?,?,? WHERE EXISTS(SELECT 1 FROM platform_connection_collection WHERE id=1)
		AND (SELECT count(*) FROM platform_connection WHERE removed=0)
		+ (SELECT count(*) FROM platform_connection_setup WHERE status='pending')<?`, c.ID, c.Kind, c.Name, c.Configuration, c.Directory, c.Enabled, nativeDirectory, maxConnections)
	if err != nil {
		return Connection{}, configurationWriteError(err)
	}
	if n, err := result.RowsAffected(); err != nil || n != 0 {
		return c, err
	}
	return Connection{}, s.capacityError(ctx)
}

func (s *Store) capacityError(ctx context.Context) error {
	var initialized bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM platform_connection_collection WHERE id=1)`).Scan(&initialized); err != nil {
		return err
	}
	if !initialized {
		return ErrUninitialized
	}
	return ErrLimit
}

// Rename cannot change a connection's account, kind or source binding.
func (s *Store) Rename(ctx context.Context, id, name string) error {
	name, err := validateName(name)
	if err != nil {
		return err
	}
	return affected(s.db.ExecContext(ctx, `UPDATE platform_connection SET name=? WHERE id=? AND removed=0`, name, id))
}

// SetEnabled changes intent only; enabling is never proof of setup readiness.
func (s *Store) SetEnabled(ctx context.Context, id string, enabled bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := affected(tx.ExecContext(ctx, `UPDATE platform_connection SET enabled=? WHERE id=? AND removed=0`, enabled, id)); err != nil {
		return err
	}
	if err := selectInitialDefault(ctx, tx, id); err != nil {
		return err
	}
	return tx.Commit()
}

func selectInitialDefault(ctx context.Context, tx *sql.Tx, id string) error {
	_, err := tx.ExecContext(ctx, `UPDATE platform_connection_collection SET default_id=?
		WHERE id=1 AND onboarding_complete=0 AND default_id IS NULL
		AND EXISTS (SELECT 1 FROM platform_connection WHERE id=? AND enabled=1 AND removed=0)
		AND NOT EXISTS (SELECT 1 FROM platform_connection WHERE id<>? AND enabled=1 AND removed=0)`, id, id, id)
	return err
}

// Remove records a tombstone after the owner has drained active work. It does
// not stop a runtime, remove credentials or delete history. The saved default
// and legacy mapping stay pinned to this ID, rather than selecting a sibling.
func (s *Store) Remove(ctx context.Context, id string) error {
	return affected(s.db.ExecContext(ctx, `UPDATE platform_connection SET removed=1,enabled=0 WHERE id=?`, id))
}

// SetDefault stores an explicit preference. The owner must verify readiness
// before calling it, and must recheck readiness on every execution admission.
func (s *Store) SetDefault(ctx context.Context, id string) error {
	return affected(s.db.ExecContext(ctx, `UPDATE platform_connection_collection SET default_id=? WHERE id=1
		AND EXISTS(SELECT 1 FROM platform_connection WHERE id=? AND removed=0 AND enabled=1)`, id, id))
}

// Default returns only the exact preferred connection, never a fallback. It
// checks persisted availability, not runtime readiness or owner connectivity.
func (s *Store) Default(ctx context.Context) (Connection, error) {
	c, err := scan(s.db.QueryRowContext(ctx, `SELECT `+columns+` FROM platform_connection
		WHERE id=(SELECT default_id FROM platform_connection_collection WHERE id=1)`))
	if err == nil && (!c.Enabled || c.Removed) {
		err = ErrUnavailable
	}
	return c, err
}

func (s *Store) CompleteOnboarding(ctx context.Context, checkedID string) error {
	return s.CompleteOnboardingWithArchive(ctx, checkedID, 0)
}

func (s *Store) CompleteOnboardingWithArchive(ctx context.Context, checkedID string, cutoff int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	// Freeze the first decision for the enabled connections in this setup.
	if _, err = tx.ExecContext(ctx, `UPDATE platform_connection SET onboarding_cutoff=? WHERE enabled=1 AND removed=0
		AND EXISTS (SELECT 1 FROM platform_connection_collection WHERE id=1 AND onboarding_complete=0)`, cutoff); err != nil {
		return err
	}
	// The default may have changed while the host inspected the account.
	err = affected(tx.ExecContext(ctx, `UPDATE platform_connection_collection SET onboarding_complete=1 WHERE id=1 AND default_id=?
		AND EXISTS(SELECT 1 FROM platform_connection WHERE id=? AND removed=0 AND enabled=1)`, checkedID, checkedID))
	if errors.Is(err, ErrNotFound) {
		return ErrUnavailable
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

// ImportChoice returns nil for ordinary imports, zero for an explicit opt-out.
func (s *Store) ImportChoice(ctx context.Context, id string) (pending bool, cutoff *int64, err error) {
	err = s.read.QueryRowContext(ctx, `SELECT onboarding_complete=0, onboarding_cutoff FROM platform_connection JOIN platform_connection_collection ON platform_connection_collection.id=1 WHERE platform_connection.id=?`, id).Scan(&pending, &cutoff)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil, nil
	}
	return pending, cutoff, err
}

func affected(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}
