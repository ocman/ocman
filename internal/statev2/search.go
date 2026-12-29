package statev2

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

type TextMatch struct {
	Key
	Platform, PartID, MessageID, Role, Snippet string
}

// SessionSearchIndexReady reports whether the background import has caught up.
func (d *DB) SessionSearchIndexReady(ctx context.Context) (bool, error) {
	var done bool
	err := d.reader().QueryRowContext(ctx, `SELECT done FROM session_search_progress WHERE id=1`).Scan(&done)
	return done, err
}

// SessionTextMatch is a session and one excerpt from its retained conversation.
type SessionTextMatch struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Directory string `json:"directory"`
	CreatedAt int64  `json:"timeCreated"`
	UpdatedAt int64  `json:"timeUpdated"`
	Snippet   string `json:"snippet"`
}

// SessionTextSearchFilter narrows SearchSessionTextFiltered before the 20-session limit.
type SessionTextSearchFilter struct {
	Directory   string
	ExcludedIDs []string
	// ArchivedAt maps session ID to the archived updated_at watermark; sessions
	// with updated_at <= watermark are excluded before limiting.
	ArchivedAt map[string]int64
}

// SearchSessionText returns at most 20 owner-local sessions, newest first.
// Excluded session IDs do not count toward the limit.
func (d *DB) SearchSessionText(ctx context.Context, owner, query string, excludedIDs ...string) ([]SessionTextMatch, error) {
	return d.SearchSessionTextFiltered(ctx, owner, query, SessionTextSearchFilter{ExcludedIDs: excludedIDs})
}

// SearchSessionTextFiltered returns at most 20 owner-local sessions, newest first,
// applying directory scope, excluded IDs, and archive watermarks before the limit.
func (d *DB) SearchSessionTextFiltered(ctx context.Context, owner, query string, filter SessionTextSearchFilter) ([]SessionTextMatch, error) {
	if owner == "" {
		return nil, fmt.Errorf("statev2: invalid session search scope")
	}
	needle := asciiLower(strings.TrimSpace(query))
	if utf8.RuneCountInString(needle) < 3 || strings.ContainsRune(needle, 0) {
		return []SessionTextMatch{}, nil
	}
	excluded := "[]"
	if len(filter.ExcludedIDs) > 0 {
		raw, err := json.Marshal(filter.ExcludedIDs)
		if err != nil {
			return nil, err
		}
		excluded = string(raw)
	}
	archived := "{}"
	if len(filter.ArchivedAt) > 0 {
		raw, err := json.Marshal(filter.ArchivedAt)
		if err != nil {
			return nil, err
		}
		archived = string(raw)
	}
	dir := strings.TrimSpace(filter.Directory)
	if dir != "/" {
		dir = strings.TrimRight(dir, "/")
	}
	phrase := searchPhrase(needle)
	var broad bool
	if err := d.reader().QueryRowContext(ctx, `SELECT EXISTS(SELECT rowid FROM session_search_fts WHERE text MATCH ? LIMIT 1 OFFSET 256)`, phrase).Scan(&broad); err != nil {
		return nil, err
	}
	if broad {
		// A popular phrase may have thousands of postings. If the newest
		// sessions already fill the page, we don't need to rank older hits.
		// Bound the probe for unusually long sessions or a sparse recent window.
		probeCtx, cancel := context.WithTimeout(ctx, 40*time.Millisecond)
		matches, err := d.readSessionSearch(probeCtx, needle, recentSessionSearchSQL, owner, excluded, archived, dir, dir, dir, dir, dir, needle)
		timedOut := errors.Is(probeCtx.Err(), context.DeadlineExceeded)
		cancel()
		if err == nil && len(matches) == 20 {
			return matches, nil
		}
		if err != nil && !timedOut {
			return nil, err
		}
	}
	return d.readSessionSearch(ctx, needle, indexedSessionSearchSQL, phrase, owner, excluded, archived, dir, dir, dir, dir, dir)
}

// searchPhrase quotes for FTS's query grammar as well as binding for SQL. "OR",
// quotes and punctuation in user input are literal, not FTS operators.
func searchPhrase(needle string) string {
	return `"` + strings.ReplaceAll(needle, `"`, `""`) + `"`
}

const searchVisible = `p.source_deleted=0 AND p.kind='text' AND m.source_deleted=0
	AND m.conversation_visible=1 AND m.role IN ('user','assistant')`

const searchHitColumns = `d.instance_id,d.session_id,d.message_id,d.part_id,s.updated_at,
	row_number() OVER (PARTITION BY d.instance_id,d.session_id ORDER BY p.created_at DESC,d.message_id,d.part_id) AS n`

const searchPartJoins = `JOIN message m ON (m.instance_id,m.session_id,m.id)=(d.instance_id,d.session_id,d.message_id)
	JOIN part p ON (p.instance_id,p.session_id,p.message_id,p.id)=(d.instance_id,d.session_id,d.message_id,d.part_id)`

const searchSessionScope = `s.id NOT IN (SELECT value FROM json_each(?))
	AND NOT EXISTS (SELECT 1 FROM json_each(?) a WHERE a.key=s.id AND s.updated_at<=a.value)
	AND (?='' OR ?='/' OR s.directory=? OR substr(s.directory,1,length(?)+1)=? || '/')`

const indexedSessionSearchSQL = `WITH hits AS (
		SELECT ` + searchHitColumns + `
		FROM session_search_fts f
		CROSS JOIN session_search_doc d ON d.doc_id=f.rowid
		JOIN instance i ON i.id=d.instance_id
		JOIN session s ON (s.instance_id,s.id)=(d.instance_id,d.session_id)
		` + searchPartJoins + `
		WHERE f.text MATCH ? AND i.owner_id=? AND s.source_deleted=0
		AND ` + searchSessionScope + ` AND ` + searchVisible + `
	)` + searchResultsSQL

const recentSessionSearchSQL = `WITH recent AS MATERIALIZED (
		SELECT s.instance_id,s.id,s.updated_at FROM session s JOIN instance i ON i.id=s.instance_id
		WHERE i.owner_id=? AND s.source_deleted=0 AND ` + searchSessionScope + `
		ORDER BY s.updated_at DESC,s.id,s.instance_id LIMIT 32
	), hits AS (
		SELECT ` + searchHitColumns + ` FROM recent s
		CROSS JOIN session_search_doc d ON (d.instance_id,d.session_id)=(s.instance_id,s.id)
		` + searchPartJoins + `
		WHERE instr(lower(p.text),?)>0 AND ` + searchVisible + `
	)` + searchResultsSQL

const searchResultsSQL = `, best AS MATERIALIZED (
		SELECT * FROM hits WHERE n=1 ORDER BY updated_at DESC,session_id,instance_id LIMIT 20
	)
	SELECT b.session_id,s.title,s.directory,s.created_at,b.updated_at,p.text FROM best b
	JOIN session s ON (s.instance_id,s.id)=(b.instance_id,b.session_id)
	JOIN part p ON (p.instance_id,p.session_id,p.message_id,p.id)=(b.instance_id,b.session_id,b.message_id,b.part_id)
	ORDER BY b.updated_at DESC,b.session_id,b.instance_id`

func (d *DB) readSessionSearch(ctx context.Context, needle, query string, args ...any) ([]SessionTextMatch, error) {
	rows, err := d.reader().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SessionTextMatch{}
	for rows.Next() {
		var match SessionTextMatch
		if err := rows.Scan(&match.ID, &match.Title, &match.Directory, &match.CreatedAt, &match.UpdatedAt, &match.Snippet); err != nil {
			return nil, err
		}
		match.Snippet = searchSnippet(match.Snippet, needle)
		out = append(out, match)
	}
	return out, rows.Err()
}

// SessionRef names one retained session by platform and session ID.
type SessionRef struct {
	Platform  string `json:"platform"`
	SessionID string `json:"session_id"`
}

// textSearchCandidates is the most index hits SearchText looks up one by one.
// Beyond it, reading the parts in session order is cheaper.
const textSearchCandidates = 2000

// textSearchPrefix bounds the runes looked up in the index: every trigram costs
// a posting list. The full needle is still compared with each candidate's text.
const textSearchPrefix = 32

const textMatchColumns = `SELECT i.id,i.platform,s.id,p.id,p.message_id,m.role,p.text `

// CROSS JOIN fixes the join order: sessions outside the scope are dropped
// before any of their text is read, and messages are only read for matches.
const scannedTextSearchSQL = textMatchColumns + `
	FROM instance i CROSS JOIN session s ON s.instance_id=i.id
	CROSS JOIN part p ON (p.instance_id,p.session_id)=(s.instance_id,s.id)
	CROSS JOIN message m ON (m.instance_id,m.session_id,m.id)=(p.instance_id,p.session_id,p.message_id)
	WHERE ` + textMatchFilter

const indexedTextSearchSQL = textMatchColumns + `
	FROM json_each(?) c CROSS JOIN session_search_doc d ON d.doc_id=c.value
	JOIN instance i ON i.id=d.instance_id
	JOIN session s ON (s.instance_id,s.id)=(d.instance_id,d.session_id)
	` + searchPartJoins + `
	WHERE ` + textMatchFilter

// textMatchFilter decides the result on both paths: index candidates are
// checked against the authoritative rows and text like scanned ones.
const textMatchFilter = `i.owner_id=? AND s.source_deleted=0 AND ` + searchVisible + `
	AND s.updated_at>=? AND (?='' OR s.directory=?) AND instr(lower(p.text),?)>0
	AND (?=0 OR (i.platform, s.id) IN (SELECT r.value->>'platform', r.value->>'session_id' FROM json_each(?) r))
	ORDER BY s.updated_at DESC,p.created_at,i.id,s.id,m.position,p.position,p.id,m.id LIMIT ?`

// SearchText searches owner-local retained user/assistant prose shown in the
// conversation, never native databases, tool payloads, hidden or deleted
// records or another owner's history.
// A non-nil within restricts matches to those sessions before limit applies,
// so ineligible sessions cannot use up the cap; nil searches every session.
func (d *DB) SearchText(ctx context.Context, owner, query, directory string, since int64, limit int, within []SessionRef) ([]TextMatch, error) {
	if owner == "" || limit < 1 || limit > 500 {
		return nil, fmt.Errorf("statev2: invalid text search scope")
	}
	needle := asciiLower(strings.TrimSpace(query))
	if needle == "" {
		return []TextMatch{}, nil
	}
	restrict, refs := 0, "[]"
	if within != nil {
		raw, err := json.Marshal(within)
		if err != nil {
			return nil, err
		}
		restrict, refs = 1, string(raw)
	}
	// One snapshot: a commit between the two reads may move text to a new doc_id.
	tx, err := d.reader().BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	candidates, indexed, err := textSearchHits(ctx, tx, needle)
	if err != nil {
		return nil, err
	}
	statement, args := scannedTextSearchSQL, []any{owner, since, directory, directory, needle, restrict, refs, limit}
	if indexed {
		statement, args = indexedTextSearchSQL, append([]any{candidates}, args...)
	}
	rows, err := tx.QueryContext(ctx, statement, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TextMatch{}
	for rows.Next() {
		var match TextMatch
		var text string
		if err := rows.Scan(&match.InstanceID, &match.Platform, &match.SessionID, &match.PartID, &match.MessageID, &match.Role, &text); err != nil {
			return nil, err
		}
		match.Snippet = searchSnippet(text, needle)
		out = append(out, match)
	}
	return out, rows.Err()
}

// textSearchHits returns the index entries that can contain needle as a JSON array.
// It reports false when the index cannot answer (an unfinished backfill, a
// needle shorter than a trigram or containing NUL) or matches too broadly to help.
func textSearchHits(ctx context.Context, tx *sql.Tx, needle string) (hits string, ok bool, err error) {
	if utf8.RuneCountInString(needle) < 3 || strings.ContainsRune(needle, 0) {
		return "", false, nil
	}
	var ready bool
	if err := tx.QueryRowContext(ctx, `SELECT done FROM session_search_progress WHERE id=1`).Scan(&ready); err != nil || !ready {
		return "", false, err
	}
	if runes := []rune(needle); len(runes) > textSearchPrefix {
		needle = string(runes[:textSearchPrefix])
	}
	var n int
	err = tx.QueryRowContext(ctx, `SELECT count(*),json_group_array(rowid) FROM (SELECT rowid FROM session_search_fts WHERE text MATCH ? LIMIT ?)`,
		searchPhrase(needle), textSearchCandidates+1).Scan(&n, &hits)
	return hits, err == nil && n <= textSearchCandidates, err
}

// asciiLower mirrors SQLite lower: ASCII only, preserving byte offsets.
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}

// searchSnippet bounds surrounding prose without splitting UTF-8 runes.
func searchSnippet(text, needle string) string {
	i := max(strings.Index(asciiLower(text), needle), 0)
	start, end := max(i-80, 0), min(i+len(needle)+80, len(text))
	for start > 0 && !utf8.RuneStart(text[start]) {
		start--
	}
	for end < len(text) && !utf8.RuneStart(text[end]) {
		end++
	}
	out := strings.Join(strings.Fields(text[start:end]), " ")
	if start > 0 {
		out = "…" + out
	}
	if end < len(text) {
		out += "…"
	}
	return out
}
