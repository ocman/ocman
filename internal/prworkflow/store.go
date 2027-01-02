// Package prworkflow persists session PR links and opt-in background watches.
package prworkflow

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
	log "github.com/sirupsen/logrus"
)

var Schema = state.ModuleSchema{Module: "pr-workflow", Tables: []string{"session_pull_request", "pr_workflow_import", "pr_conversation_route", "pr_status_cache"}, Migrations: []func(*sql.Tx) error{func(tx *sql.Tx) error {
	_, err := tx.Exec(`CREATE TABLE session_pull_request (platform TEXT NOT NULL, session_id TEXT NOT NULL, host TEXT NOT NULL, repo TEXT NOT NULL, number INTEGER NOT NULL, payload TEXT NOT NULL, PRIMARY KEY(platform,session_id,host,repo,number))`)
	return err
}, func(tx *sql.Tx) error {
	_, err := tx.Exec(`CREATE TABLE pr_workflow_import (receipt TEXT PRIMARY KEY NOT NULL)`)
	return err
}, rekeyByConversation, func(tx *sql.Tx) error {
	_, err := tx.Exec(`CREATE TABLE pr_conversation_route (session_id TEXT PRIMARY KEY NOT NULL, platform TEXT NOT NULL, execution TEXT NOT NULL)`)
	return err
}, createPRStatusCache, dropStoredPlatform, indexBackgroundLinks, indexSweepLinks}}

// rekeyByConversation keys a link by its conversation's Ocman ID alone. The
// platform an execution runs on is not part of the relation, so a platform
// switch never has to move a link. The payload keeps the platform the link
// was last written through. Two rows can only collide where a link was stored
// under the same ID on two platforms; the watching one is kept.
func rekeyByConversation(tx *sql.Tx) error {
	_, err := tx.Exec(`CREATE TABLE session_pull_request_v2 (session_id TEXT NOT NULL, host TEXT NOT NULL, repo TEXT NOT NULL, number INTEGER NOT NULL, payload TEXT NOT NULL, PRIMARY KEY(session_id,host,repo,number));
		INSERT OR IGNORE INTO session_pull_request_v2 SELECT session_id, host, repo, number, json_set(payload, '$.platform', platform) FROM session_pull_request
			ORDER BY COALESCE(json_extract(payload, '$.watching'), 0) DESC, COALESCE(json_extract(payload, '$.Pending'), '') <> '' DESC, platform;
		DROP TABLE session_pull_request;
		ALTER TABLE session_pull_request_v2 RENAME TO session_pull_request`)
	return err
}

// dropStoredPlatform removes the platform from saved links. A conversation can
// move to another platform, so the saved one only went stale. Hub rows of
// remote sessions keep it until the watch sweep hands them to their owner:
// for a session missing from the hub's catalogue it is the only address.
func dropStoredPlatform(tx *sql.Tx) error {
	_, err := tx.Exec(`UPDATE session_pull_request SET payload=json_remove(payload, '$.platform')
		WHERE COALESCE(json_extract(payload, '$.platform'), '') NOT GLOB 'r-?*:*'`)
	return err
}

// indexBackgroundLinks lets BackgroundCounts visit only the links it counts.
// Open dashboards ask every few seconds, and nearly all saved links are settled.
// The predicate is a copy on purpose: this SQL is frozen once shipped, so a
// change to backgroundCountsSQL needs a new index in a new migration.
func indexBackgroundLinks(tx *sql.Tx) error {
	_, err := tx.Exec(`CREATE INDEX session_pull_request_background ON session_pull_request(session_id)
		WHERE json_extract(payload, '$.watching') = 1 OR (COALESCE(json_extract(payload, '$.Pending'), '') <> ''
		AND COALESCE(json_extract(payload, '$.pr.status'), '') NOT IN ('merged', 'closed'))`)
	return err
}

// indexSweepLinks lets the watch sweep visit only the links it can act on. It
// cannot use the index above: a merged or closed PR's undelivered notice is not
// background work but must still be sent, and a hub row of a remote session is
// handed to its owner whether it is watched or not.
// The second index finds a repository's links, which the primary key cannot
// because it starts with the session. Like above, the predicate is a copy.
func indexSweepLinks(tx *sql.Tx) error {
	_, err := tx.Exec(`CREATE INDEX session_pull_request_sweep ON session_pull_request(host,repo,number,session_id)
		WHERE json_extract(payload, '$.watching') = 1 OR COALESCE(json_extract(payload, '$.Pending'), '') <> ''
		OR COALESCE(json_extract(payload, '$.platform'), '') GLOB 'r-?*:*';
		CREATE INDEX session_pull_request_repo ON session_pull_request(host,repo,number)`)
	return err
}

type Link struct {
	// Platform is where the conversation is active now. It is resolved from
	// SessionID when a link is used, not read back from storage.
	Platform  string       `json:"platform"`
	SessionID string       `json:"sessionId"`
	Directory string       `json:"directory"`
	RemoteID  string       `json:"remoteId"`
	Remote    forge.Remote `json:"remote"`
	Number    int          `json:"number"`
	PR        forge.PR     `json:"pr"`
	Watching  bool         `json:"watching"`
	Snapshot  *Snapshot    `json:"-"`
	Pending   string       `json:"-"`
	// Notice identifies the pending occurrence and keys its delivery receipt,
	// so equal text never aliases.
	Notice       string `json:"-"`
	Failures     int    `json:"-"`
	NextAt       int64  `json:"-"`
	CommentWakes int    `json:"-"`
	LastError    string `json:"lastError,omitempty"`
	// MetadataUnavailable describes only the current list lookup, not the saved watch.
	MetadataUnavailable bool `json:"metadataUnavailable,omitempty"`
	// Stale marks last-known metadata: the forge did not answer in time and a
	// refresh is running. The result follows as an ocman.pr.metadata event.
	Stale bool `json:"stale,omitempty"`
	// BackgroundTask is derived on read using the same lifecycle as BackgroundCounts.
	BackgroundTask bool `json:"backgroundTask,omitempty"`
	// Private durable fields are encoded separately, never sent to clients.
}

type persisted struct {
	Link
	// Platform shadows Link's. Only a remote session's route is saved; see
	// dropStoredPlatform.
	Platform     string `json:"platform,omitempty"`
	Snapshot     *Snapshot
	Pending      string
	Notice       string `json:",omitempty"`
	Failures     int
	NextAt       int64
	CommentWakes int
}

func (l Link) encode() ([]byte, error) {
	p := persisted{Link: l, Snapshot: l.Snapshot, Pending: l.Pending, Notice: l.Notice, Failures: l.Failures, NextAt: l.NextAt, CommentWakes: l.CommentWakes}
	if owner, _ := platforms.SplitPlatformID(l.Platform); owner != "" {
		p.Platform = l.Platform
	}
	return json.Marshal(p)
}

// link restores the fields that are encoded separately. Platform stays empty
// unless the row is a remote session's.
func (p persisted) link() Link {
	l := p.Link
	l.Platform = p.Platform
	l.Snapshot, l.Pending, l.Notice, l.Failures, l.NextAt, l.CommentWakes = p.Snapshot, p.Pending, p.Notice, p.Failures, p.NextAt, p.CommentWakes
	return l
}

func (l Link) hasBackgroundTask() bool {
	return l.Watching || (l.Pending != "" && l.PR.Status != "merged" && l.PR.Status != "closed")
}

// errLinkGone reports that a link read earlier was unlinked meanwhile.
var errLinkGone = errors.New("linked PR no longer stored under this session")

// put inserts or replaces a new link. Writing back a link read earlier uses
// update.
func (m *Module) put(ctx context.Context, l Link) error {
	return m.save(ctx, l, `INSERT INTO session_pull_request VALUES(?1,?2,?3,?4,?5) ON CONFLICT(session_id,host,repo,number) DO UPDATE SET payload=excluded.payload`)
}

// update writes back a link read earlier, only while its row still exists, so
// a sweep holding an older snapshot across a forge read cannot restore a link
// that was unlinked meanwhile.
func (m *Module) update(ctx context.Context, l Link) error {
	return m.save(ctx, l, updateLinkSQL)
}

const updateLinkSQL = `UPDATE session_pull_request SET payload=?5
	WHERE session_id=?1 AND host=?2 AND repo=?3 AND number=?4`

// updateStatus is update for a PR status observed at checked. It writes nothing
// and returns errLinkGone when the status cache holds a different observation
// that is not older, because that one won the race. The caller has recorded its
// own observation there, so every later one is visible. A merge is final, so it
// is always written.
func (m *Module) updateStatus(ctx context.Context, l Link, checked time.Time) error {
	if l.PR.Status == "merged" {
		return m.update(ctx, l)
	}
	observed := l.PR
	observed.Body = "" // as savePRStatus stores it
	metadata, err := json.Marshal(observed)
	if err != nil {
		return err
	}
	return m.save(ctx, l, updateLinkSQL+` AND NOT EXISTS (SELECT 1 FROM pr_status_cache WHERE url=?6 AND metadata<>?7
		AND (next_check_at IS NULL OR next_check_at>=?8))`, prStatusURL(l), string(metadata), checked.Add(sidebarMetadataTTL).UnixMilli())
}

// saveMergedLinks changes all matching rows on this owner in one transaction.
// Update by PR identity so every conversation linked to the PR is included and
// conversation-specific fields, such as the checkout and Git remote, stay intact.
func (m *Module) saveMergedLinks(ctx context.Context, link Link, pr forge.PR) error {
	payload, err := json.Marshal(pr)
	if err != nil {
		return err
	}
	tx, err := m.d.DB.SQL().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := savePRStatus(ctx, tx, link, pr, m.now()); err != nil {
		return err
	}
	// Legacy hub rows for remote sessions must reach their owners unchanged.
	// GitHub's ASCII owner and repository names are case-insensitive, but the
	// stored spelling remains part of each session's link key.
	const match = `host=?1 AND number=?3 AND json_extract(payload, '$.remoteId')='local'
		AND COALESCE(json_extract(payload, '$.platform'), '') NOT GLOB 'r-?*:*' AND (repo=?2 OR (?1='github.com' AND repo=?2 COLLATE NOCASE))`
	host, repo, number := link.Remote.Host, link.Remote.Repo, link.Number
	if _, err := tx.ExecContext(ctx, `DELETE FROM pr_workflow_import WHERE receipt IN (
		SELECT ?4 || json_extract(payload, '$.Notice') FROM session_pull_request WHERE `+match+`
		AND json_extract(payload, '$.Notice') <> '')`, host, repo, number, noticeReceipt("")); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `UPDATE session_pull_request SET payload=json_set(
		json_remove(payload, '$.Notice', '$.lastError', '$.backgroundTask', '$.metadataUnavailable'),
		'$.pr', json(?4), '$.watching', json('false'), '$.Snapshot', NULL, '$.Pending', '',
		'$.Failures', 0, '$.NextAt', 0, '$.CommentWakes', 0)
		WHERE `+match+` RETURNING session_id`, host, repo, number, string(payload))
	if err != nil {
		return err
	}
	defer rows.Close()
	var changed []Link
	for rows.Next() {
		var l Link
		if err := rows.Scan(&l.SessionID); err != nil {
			return err
		}
		changed = append(changed, l)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	for _, l := range changed {
		m.changed(ctx, l)
	}
	return nil
}

func (m *Module) save(ctx context.Context, l Link, query string, extra ...any) error {
	if m.d.DB == nil {
		return sql.ErrConnDone
	}
	if l.Pending == "" {
		l.Notice = ""
	}
	b, err := l.encode()
	if err != nil {
		return err
	}
	err = m.retiringNotice(ctx, l, l.Notice, func(tx *sql.Tx) (sql.Result, error) {
		args := append([]any{l.SessionID, l.Remote.Host, l.Remote.Repo, l.Number, string(b)}, extra...)
		return tx.ExecContext(ctx, query, args...)
	})
	if err == nil {
		m.changed(ctx, l)
	}
	return err
}

// changed announces a durable change on the platform the conversation is
// active on now, which can differ from the one the link was written through.
func (m *Module) changed(ctx context.Context, l Link) {
	if m.d.Changed == nil {
		return
	}
	platform, err := m.currentPlatform(ctx, l)
	if err != nil {
		// The change is saved, so announce it with what the caller knows.
		log.WithError(err).WithField("session_id", l.SessionID).Warn("resolving a changed PR link's platform")
		platform = l.Platform
	}
	m.d.Changed(platform, l.SessionID)
}

// retiringNotice runs write in one transaction with retiring the delivery
// receipt of the row's stored notice when write replaces or discards it.
func (m *Module) retiringNotice(ctx context.Context, l Link, keep string, write func(*sql.Tx) (sql.Result, error)) error {
	tx, err := m.d.DB.SQL().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var stored string
	err = tx.QueryRowContext(ctx, `SELECT COALESCE(json_extract(payload, '$.Notice'), '') FROM session_pull_request WHERE session_id=? AND host=? AND repo=? AND number=?`, l.SessionID, l.Remote.Host, l.Remote.Repo, l.Number).Scan(&stored)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	result, err := write(tx)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return errLinkGone
	}
	if stored != "" && stored != keep {
		if _, err := tx.ExecContext(ctx, `DELETE FROM pr_workflow_import WHERE receipt=?`, noticeReceipt(stored)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// links reads one conversation's links, or every link when id is empty.
func (m *Module) links(ctx context.Context, id string) ([]Link, error) {
	if m.d.DB == nil {
		return []Link{}, nil
	}
	if id != "" {
		return m.queryLinksOn(ctx, m.d.DB.SQL(), " WHERE session_id=?", id)
	}
	return m.queryLinksOn(ctx, m.d.DB.SQL(), "")
}

// storedLink re-reads the row a link was loaded from, or errLinkGone.
func (m *Module) storedLink(ctx context.Context, l Link) (Link, error) {
	if m.d.DB == nil {
		return Link{}, sql.ErrConnDone
	}
	links, err := m.queryLinksOn(ctx, m.d.DB.SQL(), " WHERE session_id=? AND host=? AND repo=? AND number=?", l.SessionID, l.Remote.Host, l.Remote.Repo, l.Number)
	if err != nil {
		return Link{}, err
	}
	if len(links) == 0 {
		return Link{}, errLinkGone
	}
	return links[0], nil
}

func (m *Module) readLinks(ctx context.Context, id string) ([]Link, error) {
	if m.d.DB == nil {
		return []Link{}, nil
	}
	if id != "" {
		return m.queryLinksOn(ctx, m.d.DB.ReadOnlySQL(), " WHERE session_id=?", id)
	}
	return m.queryLinksOn(ctx, m.d.DB.ReadOnlySQL(), "")
}

// readPlatformLinks lists the links of conversations active on platform now. It
// also counts the links to each PR, by prStatusURL, across all platforms.
func (m *Module) readPlatformLinks(ctx context.Context, platform string) ([]Link, map[string]int, error) {
	links, err := m.readLinks(ctx, "")
	if err != nil {
		return nil, nil, err
	}
	sharing := make(map[string]int, len(links))
	for _, l := range links {
		sharing[prStatusURL(l)]++
	}
	links, err = m.onPlatform(ctx, links, platform)
	return links, sharing, err
}

// onPlatform keeps the links whose conversation is active on platform, and
// names that platform on each.
func (m *Module) onPlatform(ctx context.Context, links []Link, platform string) ([]Link, error) {
	current, err := m.currentPlatforms(ctx, links)
	if err != nil {
		return nil, err
	}
	result := links[:0]
	for i, l := range links {
		if l.Platform = current[i]; l.Platform == platform {
			result = append(result, l)
		}
	}
	return result, nil
}

const (
	linkColumns = `SELECT payload FROM session_pull_request`
	linkOrder   = ` ORDER BY host,repo,number,session_id`
	// sweepWhere must stay the predicate of the index made by indexSweepLinks,
	// or SQLite stops using it and parses the payload of every saved link.
	sweepWhere = ` WHERE json_extract(payload, '$.watching') = 1 OR COALESCE(json_extract(payload, '$.Pending'), '') <> ''
	OR COALESCE(json_extract(payload, '$.platform'), '') GLOB 'r-?*:*'`
)

func (m *Module) queryLinksOn(ctx context.Context, db *sql.DB, where string, args ...any) ([]Link, error) {
	result := []Link{}
	if m.d.DB == nil || db == nil {
		return result, nil
	}
	rows, err := db.QueryContext(ctx, linkColumns+where+linkOrder, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var p persisted
		if err := json.Unmarshal([]byte(raw), &p); err != nil {
			return nil, err
		}
		l := p.link()
		l.BackgroundTask = l.hasBackgroundTask()
		result = append(result, l)
	}
	return result, rows.Err()
}

func (m *Module) remove(ctx context.Context, l Link) error {
	err := m.retiringNotice(ctx, l, "", func(tx *sql.Tx) (sql.Result, error) {
		return tx.ExecContext(ctx, `DELETE FROM session_pull_request WHERE session_id=? AND host=? AND repo=? AND number=?`, l.SessionID, l.Remote.Host, l.Remote.Repo, l.Number)
	})
	if err == nil {
		m.changed(ctx, l)
	}
	return err
}

// noticeReceipt shares the import receipt table; the prefix keeps the two
// receipt kinds apart.
func noticeReceipt(notice string) string {
	return "notice:" + notice
}

func newNotice() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (m *Module) hasReceipt(ctx context.Context, receipt string) (bool, error) {
	if m.d.DB == nil {
		return false, sql.ErrConnDone
	}
	var found int
	err := m.d.DB.SQL().QueryRowContext(ctx, `SELECT 1 FROM pr_workflow_import WHERE receipt=?`, receipt).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (m *Module) addReceipt(ctx context.Context, receipt string) error {
	_, err := m.d.DB.SQL().ExecContext(ctx, `INSERT INTO pr_workflow_import VALUES(?) ON CONFLICT DO NOTHING`, receipt)
	return err
}

// targetLinks reads t's links for a request, named by the platform t's
// conversation is active on. writable reads from the writer, as a change must.
func (m *Module) targetLinks(ctx context.Context, t Target, writable bool) ([]Link, error) {
	read := m.readLinks
	if writable {
		read = m.links
	}
	links, err := read(ctx, t.SessionID)
	for i := range links {
		links[i].Platform = t.Platform
	}
	return links, err
}
