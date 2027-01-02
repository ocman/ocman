// Package sessionhandoff maps one public conversation to a sequence of
// immutable catalogue bindings. Native identities never cross an owner boundary.
package sessionhandoff

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

var Schema = state.ModuleSchema{Module: "sessionhandoff", Tables: []string{"session_segment"}, Migrations: []func(*sql.Tx) error{func(tx *sql.Tx) error {
	_, err := tx.Exec(`CREATE TABLE session_segment (
 root TEXT NOT NULL, seq INTEGER NOT NULL, binding TEXT NOT NULL, platform TEXT NOT NULL,
 start_count INTEGER NOT NULL, end_count INTEGER, pending TEXT NOT NULL DEFAULT '', confirmed INTEGER NOT NULL DEFAULT 1,
 PRIMARY KEY(root,seq));
 CREATE UNIQUE INDEX session_segment_active ON session_segment(root) WHERE end_count IS NULL;
 CREATE INDEX session_segment_binding ON session_segment(binding)`)
	return err
}, func(tx *sql.Tx) error {
	_, err := tx.Exec(`ALTER TABLE session_segment ADD COLUMN delivered_hash BLOB`)
	return err
}, func(tx *sql.Tx) error {
	_, err := tx.Exec(`ALTER TABLE session_segment ADD COLUMN failure_start_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE session_segment ADD COLUMN failure_end_at INTEGER NOT NULL DEFAULT 0`)
	return err
}}}

type Segment struct {
	Digest                       []byte
	Confirmed                    bool
	Root, Binding, Platform      string
	Seq, Start                   int
	End                          sql.NullInt64
	FailureStartAt, FailureEndAt int64
	Pending                      string
}

type Module struct {
	Deps
	locks     sync.Map
	switching sync.Map
	admitMu   sync.Mutex // orders switching with admitted; see fence.go
	admitted  map[string]*admission
	settle    time.Duration // verification and drain wait; tests shorten it
}

// Sidebar returns one row per public conversation. Count each retired
// execution once even if the user has switched back to it several times.
type SidebarBinding struct {
	Root, Original, Platform, Binding string
	Retired                           int
}

func (m *Module) Sidebar(ctx context.Context) ([]SidebarBinding, error) {
	if m.Store == nil {
		return nil, nil
	}
	rows, err := m.Store.SQL().QueryContext(ctx, `SELECT a.root,o.platform,a.platform,a.binding,count(distinct s.binding)-1
 FROM session_segment a JOIN session_segment o ON o.root=a.root AND o.seq=0
 JOIN session_segment s ON s.root=a.root WHERE a.end_count IS NULL GROUP BY a.root`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var bindings []SidebarBinding
	for rows.Next() {
		var b SidebarBinding
		if err := rows.Scan(&b.Root, &b.Original, &b.Platform, &b.Binding, &b.Retired); err != nil {
			return nil, err
		}
		bindings = append(bindings, b)
	}
	return bindings, rows.Err()
}

// stateBindingsQuery seeks by root and by active binding. CROSS JOIN keeps the
// few requested IDs as the outer loop.
const stateBindingsQuery = `WITH ids(id) AS (SELECT value FROM json_each(?)), roots(root) AS (
 SELECT s.root FROM ids CROSS JOIN session_segment s ON s.root=ids.id AND s.end_count IS NULL
 UNION SELECT s.root FROM ids CROSS JOIN session_segment s ON s.binding=ids.id WHERE s.end_count IS NULL)
SELECT a.root,o.platform,a.platform,a.binding FROM roots r
 CROSS JOIN session_segment a ON a.root=r.root AND a.end_count IS NULL
 CROSS JOIN session_segment o ON o.root=a.root AND o.seq=0`

// BindingsCommitted returns the switched conversations among ids, given as
// public IDs or active bindings, without retired counts. It is a passive read
// from the committed pool.
func (m *Module) BindingsCommitted(ctx context.Context, ids []string) ([]SidebarBinding, error) {
	if m.Store == nil || len(ids) == 0 {
		return nil, nil
	}
	list, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := m.Store.ReadOnlySQL().QueryContext(ctx, stateBindingsQuery, string(list))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var bindings []SidebarBinding
	for rows.Next() {
		var b SidebarBinding
		if err := rows.Scan(&b.Root, &b.Original, &b.Platform, &b.Binding); err != nil {
			return nil, err
		}
		bindings = append(bindings, b)
	}
	return bindings, rows.Err()
}

// ArchiveBindings indexes all switched executions once per scheduled sweep.
// An empty key marks a retired execution whose activity no longer drives TTL.
func (m *Module) ArchiveBindings(ctx context.Context, scope func(string) string) (map[string]state.Key, error) {
	rows, err := m.Store.SQL().QueryContext(ctx, `SELECT DISTINCT s.binding,a.binding,a.root,o.platform FROM session_segment s
 JOIN session_segment a ON a.root=s.root AND a.end_count IS NULL
 JOIN session_segment o ON o.root=s.root AND o.seq=0`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	keys := map[string]state.Key{}
	for rows.Next() {
		var id, active, root, original string
		if err := rows.Scan(&id, &active, &root, &original); err != nil {
			return nil, err
		}
		if id == active {
			keys[id] = state.Key{Platform: scope(original), SessionID: root}
		} else {
			keys[id] = state.Key{}
		}
	}
	return keys, rows.Err()
}

func (m *Module) Original(ctx context.Context, root string) (string, error) {
	return original(ctx, m.Store.SQL(), root)
}

// OriginalCommitted is Original on the committed reader pool, for passive reads.
func (m *Module) OriginalCommitted(ctx context.Context, root string) (string, error) {
	return original(ctx, m.Store.ReadOnlySQL(), root)
}

func original(ctx context.Context, q *sql.DB, root string) (string, error) {
	var platform string
	err := q.QueryRowContext(ctx, `SELECT platform FROM session_segment WHERE root=? AND seq=0`, root).Scan(&platform)
	return platform, err
}

// Lock serializes switch admission with mutations on the same conversation.
func (m *Module) Lock(id string) (func(), bool) {
	if _, busy := m.locks.LoadOrStore(id, true); busy {
		return nil, false
	}
	return func() { m.locks.Delete(id) }, true
}

func (m *Module) Active(ctx context.Context, id string) (Segment, error) {
	if m.Store == nil {
		return Segment{}, nil
	}
	return active(ctx, m.Store.SQL(), id)
}

// ActiveCommitted reads the active segment from the committed reader pool, for
// passive reads that must not wait on a switch holding the writer.
func (m *Module) ActiveCommitted(ctx context.Context, id string) (Segment, error) {
	if m.Store == nil {
		return Segment{}, nil
	}
	return active(ctx, m.Store.ReadOnlySQL(), id)
}

const activePlatformsQuery = `SELECT ids.value,a.platform FROM json_each(?) ids CROSS JOIN session_segment a
 ON a.root=(SELECT root FROM session_segment WHERE binding=ids.value LIMIT 1) AND a.end_count IS NULL`

// ActivePlatforms names the platform ActiveCommitted finds for each of ids, in
// one query. Conversations that never switched are omitted. Unlike
// BindingsCommitted it also resolves retired executions.
func (m *Module) ActivePlatforms(ctx context.Context, ids []string) (map[string]string, error) {
	if m.Store == nil || len(ids) == 0 {
		return nil, nil
	}
	list, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := m.Store.ReadOnlySQL().QueryContext(ctx, activePlatformsQuery, string(list))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	active := map[string]string{}
	for rows.Next() {
		var id, platform string
		if err := rows.Scan(&id, &platform); err != nil {
			return nil, err
		}
		active[id] = platform
	}
	return active, rows.Err()
}

func active(ctx context.Context, q *sql.DB, id string) (Segment, error) {
	var a Segment
	err := q.QueryRowContext(ctx, `SELECT root,binding,platform,seq,start_count,pending,delivered_hash,confirmed,failure_start_at FROM session_segment WHERE root=(SELECT root FROM session_segment WHERE binding=? LIMIT 1) AND end_count IS NULL`, id).Scan(&a.Root, &a.Binding, &a.Platform, &a.Seq, &a.Start, &a.Pending, &a.Digest, &a.Confirmed, &a.FailureStartAt)
	if errors.Is(err, sql.ErrNoRows) {
		return a, nil
	}
	return a, err
}

func (m *Module) closed(ctx context.Context, root string) ([]Segment, error) {
	rows, err := m.Store.SQL().QueryContext(ctx, `SELECT binding,platform,start_count,end_count,seq,confirmed,delivered_hash,failure_start_at,failure_end_at FROM session_segment WHERE root=? AND end_count IS NOT NULL ORDER BY seq DESC`, root)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []Segment
	for rows.Next() {
		s := Segment{Root: root}
		if err := rows.Scan(&s.Binding, &s.Platform, &s.Start, &s.End, &s.Seq, &s.Confirmed, &s.Digest, &s.FailureStartAt, &s.FailureEndAt); err != nil {
			return nil, err
		}
		result = append(result, s)
	}
	return result, rows.Err()
}

// commit retires old and activates next. also runs in the same transaction,
// so state moved with the switch commits or rolls back with it.
func (m *Module) commit(ctx context.Context, old, next Segment, count int, also ...func(context.Context, *sql.Tx) error) error {
	tx, err := m.Store.SQL().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if old.Seq == 0 {
		_, err = tx.ExecContext(ctx, `INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count,failure_end_at) VALUES(?,0,?,?,0,?,?)`, old.Root, old.Binding, old.Platform, count, old.FailureEndAt)
	} else {
		var result sql.Result
		result, err = tx.ExecContext(ctx, `UPDATE session_segment SET end_count=?,confirmed=confirmed AND pending='',pending='',failure_end_at=? WHERE root=? AND seq=? AND end_count IS NULL`, count, old.FailureEndAt, old.Root, old.Seq)
		if err == nil {
			if n, _ := result.RowsAffected(); n != 1 {
				return errors.New("session changed during switch")
			}
		}
	}
	if err != nil {
		return err
	}
	if next.FailureStartAt != 0 {
		_, err = tx.ExecContext(ctx, `UPDATE session_segment SET failure_end_at=? WHERE root=? AND seq=(
 SELECT MAX(seq) FROM session_segment WHERE root=? AND platform=? AND binding=? AND end_count IS NOT NULL)`,
			next.FailureStartAt, old.Root, old.Root, next.Platform, next.Binding)
		if err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO session_segment(root,seq,binding,platform,start_count,pending,confirmed,failure_start_at) VALUES(?,?,?,?,?,?,0,?)`, old.Root, old.Seq+1, next.Binding, next.Platform, next.Start, next.Pending, next.FailureStartAt)
	if err != nil {
		return err
	}
	for _, f := range also {
		if err := f(ctx, tx); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (m *Module) Delivered(ctx context.Context, a Segment, message string) error {
	digest := sha256.Sum256([]byte(message))
	_, err := m.Store.SQL().ExecContext(ctx, `UPDATE session_segment SET pending='',confirmed=1,delivered_hash=CASE WHEN pending<>'' THEN ? ELSE NULL END WHERE root=? AND seq=? AND binding=?`, digest[:], a.Root, a.Seq, a.Binding)
	return err
}

type projectionTarget struct{ root, platform string }

// Projection maps switched execution bindings to their public conversation root
// and active platform. Load once per response and reuse across Apply and
// ApplyCreators so a sidebar read does not scan session_segment twice.
type Projection struct {
	aliases map[string]string
	roots   map[string]projectionTarget
}

// LoadProjection reads the current handoff mapping once.
func (m *Module) LoadProjection(ctx context.Context) (*Projection, error) {
	if m.Store == nil {
		return nil, nil
	}
	links, err := m.Store.SQL().QueryContext(ctx, `SELECT DISTINCT s.binding,a.binding,a.root,a.platform FROM session_segment s JOIN session_segment a ON a.root=s.root AND a.end_count IS NULL`)
	if err != nil {
		return nil, err
	}
	defer links.Close()
	p := &Projection{aliases: map[string]string{}, roots: map[string]projectionTarget{}}
	for links.Next() {
		var id, active, root, platform string
		if err := links.Scan(&id, &active, &root, &platform); err != nil {
			return nil, err
		}
		p.roots[id] = projectionTarget{root: root, platform: platform}
		if id == active {
			p.aliases[id] = root
		} else {
			p.aliases[id] = ""
		}
	}
	if err := links.Err(); err != nil {
		return nil, err
	}
	return p, nil
}

// Apply removes inactive execution rows and rewrites IDs, parent links and any
// already-attached creator links to the public conversation root. ExecutionID
// keeps the replaced ID, the only one the row's platform can read.
func (p *Projection) Apply(rows []db.Session) []db.Session {
	if p == nil || len(rows) == 0 {
		return rows
	}
	out := rows[:0]
	for _, row := range rows {
		if root, ok := p.aliases[row.ID]; ok {
			if root == "" {
				continue
			}
			row.ID, row.ExecutionID = root, row.ID
		}
		// Children keep the execution that spawned them; show them under the conversation.
		if t, ok := p.roots[row.ParentID]; ok {
			row.ParentID = t.root
		}
		if row.Creator != nil {
			if t, ok := p.roots[row.Creator.SessionID]; ok {
				creator := *row.Creator
				creator.SessionID = t.root
				if t.platform != "" {
					creator.Platform = t.platform
				}
				row.Creator = &creator
			}
		}
		out = append(out, row)
	}
	return out
}

// ApplyCreators rewrites creator links on already-projected rows so a child
// created by a switched conversation stays attached to its public root and
// active platform without scanning session_segment a second time.
func (p *Projection) ApplyCreators(rows []db.Session) {
	if p == nil || len(rows) == 0 {
		return
	}
	for i := range rows {
		if rows[i].Creator == nil {
			continue
		}
		if t, ok := p.roots[rows[i].Creator.SessionID]; ok {
			creator := *rows[i].Creator
			creator.SessionID = t.root
			if t.platform != "" {
				creator.Platform = t.platform
			}
			rows[i].Creator = &creator
		}
	}
}

// Project removes inactive execution rows before the sidebar page is cut.
func (m *Module) Project(ctx context.Context, rows []db.Session) ([]db.Session, error) {
	if m.Store == nil || len(rows) == 0 {
		return rows, nil
	}
	p, err := m.LoadProjection(ctx)
	if err != nil {
		return nil, err
	}
	return p.Apply(rows), nil
}

// ProjectLineageCommitted projects a single row's parent and creator links
// from the committed reader pool, for passive compact-row reads that must not
// wait on a switch holding the writer.
func (m *Module) ProjectLineageCommitted(ctx context.Context, row *db.Session) error {
	if m.Store == nil || row == nil {
		return nil
	}
	if row.ParentID != "" {
		a, err := m.ActiveCommitted(ctx, row.ParentID)
		if err != nil {
			return err
		}
		if a.Root != "" {
			row.ParentID = a.Root
		}
	}
	if row.Creator != nil && row.Creator.SessionID != "" {
		a, err := m.ActiveCommitted(ctx, row.Creator.SessionID)
		if err != nil {
			return err
		}
		if a.Root != "" {
			creator := *row.Creator
			creator.SessionID = a.Root
			if a.Platform != "" {
				creator.Platform = a.Platform
			}
			row.Creator = &creator
		}
	}
	return nil
}

// ProjectDetail applies Project to a session that is not itself a switched
// conversation, such as a child spawned after a switch.
func (m *Module) ProjectDetail(ctx context.Context, d *platforms.SessionDetail) error {
	if d == nil || d.Session == nil {
		return nil
	}
	rows, err := m.Project(ctx, []db.Session{*d.Session})
	if err != nil || len(rows) == 0 {
		return err
	}
	*d.Session = rows[0]
	if d.Creator != nil && d.Session.Creator != nil {
		d.Creator = d.Session.Creator
	}
	d.SessionTree, err = m.Project(ctx, d.SessionTree)
	return err
}
