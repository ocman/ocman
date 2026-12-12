package state

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

var (
	ErrInboxTitleRequired = errors.New("inbox title is required")
	ErrInboxBodyRequired  = errors.New("inbox body is required")
	ErrInboxCategory      = errors.New("invalid inbox category")
)

const (
	InboxGeneral            = "general"
	InboxPermissionCategory = "permission"
	InboxFactory            = "factory"
	InboxRoutine            = "routine"
)

type InboxPermission struct {
	// ItemID is an adapter-provided opaque deduplication identity during
	// native-key cutover. It is never accepted from or returned in JSON.
	ItemID   string `json:"-"`
	Platform string `json:"platform"`
	// ConnectionID routes Inbox actions without changing the native-kind audit
	// namespace in Platform. Empty retains legacy kind-based routing.
	ConnectionID string         `json:"connectionId,omitempty"`
	SessionID    string         `json:"sessionId"`
	PermissionID string         `json:"permissionId"`
	Permission   string         `json:"permission"`
	Patterns     []string       `json:"patterns"`
	Always       []string       `json:"always,omitempty"`
	Metadata     map[string]any `json:"metadata,omitempty"`
}

type InboxSession struct {
	Platform  string `json:"platform"`
	SessionID string `json:"sessionId"`
	Title     string `json:"title,omitempty"`
}

// InboxItem is one durable message owned by this ocman instance.
type InboxItem struct {
	ID         string           `json:"id"`
	Title      string           `json:"title"`
	Body       string           `json:"body"`
	CreatedAt  int64            `json:"createdAt"`
	ReadAt     int64            `json:"readAt,omitempty"`
	ArchivedAt int64            `json:"archivedAt,omitempty"`
	Category   string           `json:"category"`
	Permission *InboxPermission `json:"permission,omitempty"`
	Session    *InboxSession    `json:"session,omitempty"`
}

type InboxKey struct {
	RemoteID string
	ItemID   string
}

const inboxItemColumns = `id, title, body, created_at, read_at, archived_at, category, permission_json, session_json`

func scanInboxItem(scanner rowScanner) (InboxItem, error) {
	var item InboxItem
	var readAt, archivedAt sql.NullInt64
	var permissionJSON, sessionJSON string
	err := scanner.Scan(&item.ID, &item.Title, &item.Body, &item.CreatedAt, &readAt, &archivedAt, &item.Category, &permissionJSON, &sessionJSON)
	if err == nil && permissionJSON != "" {
		err = json.Unmarshal([]byte(permissionJSON), &item.Permission)
	}
	if err == nil && sessionJSON != "" {
		err = json.Unmarshal([]byte(sessionJSON), &item.Session)
	}
	if item.Permission != nil && item.Permission.ConnectionID != "" {
		// Inbox responses use the exact account; audit/history readers consume
		// the unmodified stored payload and retain its native platform kind.
		item.Permission.Platform = item.Permission.ConnectionID
		if item.Session != nil && item.Session.SessionID == item.Permission.SessionID {
			item.Session.Platform = item.Permission.ConnectionID
		}
	}
	if item.Session == nil && item.Permission != nil {
		item.Session = &InboxSession{Platform: item.Permission.Platform, SessionID: item.Permission.SessionID}
	}
	if readAt.Valid {
		item.ReadAt = readAt.Int64
	}
	if archivedAt.Valid {
		item.ArchivedAt = archivedAt.Int64
	}
	return item, err
}

func (d *DB) CreateSessionInboxItem(ctx context.Context, title, body, category string, session *InboxSession) (InboxItem, error) {
	// Permission items can only be created from the permission lifecycle.
	if category != InboxGeneral && category != InboxFactory && category != InboxRoutine {
		return InboxItem{}, ErrInboxCategory
	}
	title, body = strings.TrimSpace(title), strings.TrimSpace(body)
	if title == "" {
		return InboxItem{}, ErrInboxTitleRequired
	}
	if body == "" {
		return InboxItem{}, ErrInboxBodyRequired
	}
	if session != nil && (strings.TrimSpace(session.Platform) == "" || strings.TrimSpace(session.SessionID) == "") {
		return InboxItem{}, errors.New("originating session requires platform and session ID")
	}
	sessionJSON, err := json.Marshal(session)
	if err != nil {
		return InboxItem{}, err
	}
	id, err := uuid.NewRandom()
	if err != nil {
		return InboxItem{}, fmt.Errorf("generating Inbox item ID: %w", err)
	}
	item := InboxItem{ID: id.String(), Title: title, Body: body, CreatedAt: time.Now().UnixMilli(), Category: category, Session: session}
	if _, err := d.db.ExecContext(ctx, `INSERT INTO inbox_item (`+inboxItemColumns+`) VALUES (?, ?, ?, ?, NULL, NULL, ?, '', ?)`, item.ID, item.Title, item.Body, item.CreatedAt, category, string(sessionJSON)); err != nil {
		return InboxItem{}, fmt.Errorf("creating Inbox item: %w", err)
	}
	return item, nil
}

func (d *DB) NotifySessionInbox(ctx context.Context, title, body, category, platform, sessionID string) error {
	_, err := d.CreateSessionInboxItem(ctx, title, body, category, &InboxSession{Platform: platform, SessionID: sessionID})
	return err
}

func permissionInboxID(platform, sessionID, permissionID string) string {
	return "permission-" + uuid.NewSHA1(uuid.NameSpaceOID, []byte(platform+"\x00"+sessionID+"\x00"+permissionID)).String()
}

// EnsurePermissionInboxItem never reopens a resolved or manually archived request.
func (d *DB) EnsurePermissionInboxItem(ctx context.Context, permission InboxPermission) error {
	if permission.Platform == "" || permission.SessionID == "" || permission.PermissionID == "" {
		return errors.New("permission platform, session and request ID are required")
	}
	if permission.Patterns == nil {
		permission.Patterns = []string{}
	}
	payload, err := json.Marshal(permission)
	if err != nil {
		return err
	}
	itemID := permission.ItemID
	if itemID == "" {
		itemID = permissionInboxID(permission.Platform, permission.SessionID, permission.PermissionID)
	}
	title := "Permission requested: " + permission.Permission
	body := "A session is waiting for your permission. Review the request below before responding."
	// A fast reply can create a tombstone before the asked event is observed.
	// Retain the original request for history without reopening its notification.
	_, err = d.db.ExecContext(ctx, `INSERT INTO inbox_item (`+inboxItemColumns+`) VALUES (?, ?, ?, ?, NULL, NULL, 'permission', ?, '')
		ON CONFLICT(id) DO UPDATE SET permission_json = excluded.permission_json
		WHERE inbox_item.permission_json = ''`, itemID, title, body, time.Now().UnixMilli(), string(payload))
	return err
}

// A tombstone also handles a reply arriving before the corresponding asked event.
func (d *DB) ResolvePermissionInboxItem(ctx context.Context, platform, sessionID, permissionID string) error {
	return d.ResolvePermissionInboxItemKey(ctx, permissionInboxID(platform, sessionID, permissionID), platform, sessionID, permissionID)
}

// ResolvePermissionInboxItemKey preserves an adapter's stable opaque key while
// storing only the canonical session reference in the notification itself.
func (d *DB) ResolvePermissionInboxItemKey(ctx context.Context, key, platform, sessionID, permissionID string) error {
	return d.ResolvePermissionInboxItemScopes(ctx, key, platform, platform, sessionID, permissionID)
}

// ResolvePermissionInboxItemScopes keeps tombstone navigation in the exact
// connection while lifecycle facts retain the native-kind audit namespace.
func (d *DB) ResolvePermissionInboxItemScopes(ctx context.Context, key, routePlatform, auditPlatform, sessionID, permissionID string) error {
	if key == "" {
		return errors.New("permission Inbox key is required")
	}
	now := time.Now().UnixMilli()
	_, err := d.db.ExecContext(ctx, `INSERT INTO inbox_item (`+inboxItemColumns+`) VALUES (?, 'Permission resolved', 'This permission request has been handled.', ?, NULL, ?, 'permission', '', json_object('platform', ?, 'sessionId', ?))
		ON CONFLICT(id) DO UPDATE SET archived_at = COALESCE(inbox_item.archived_at, excluded.archived_at)`, key, now, now, routePlatform, sessionID)
	if err != nil {
		return err
	}
	return d.UpsertPermissionLifecycle(ctx, PermissionLifecycle{Platform: auditPlatform, SessionID: sessionID, PermissionID: permissionID, ResolvedAt: now})
}

// ListInboxItems returns active items newest first.
func (d *DB) ListInboxItems(ctx context.Context) ([]InboxItem, error) {
	return d.listInboxItems(ctx, false)
}

func (d *DB) ListArchivedInboxItems(ctx context.Context) ([]InboxItem, error) {
	return d.listInboxItems(ctx, true)
}

func (d *DB) listInboxItems(ctx context.Context, archived bool) ([]InboxItem, error) {
	return d.ListInboxItemPage(ctx, archived, nil, -1)
}

type InboxCursor struct {
	CreatedAt int64  `json:"createdAt"`
	ID        string `json:"id"`
}

// ListInboxItemPage returns up to limit items after the given cursor, newest first.
// A negative limit returns all remaining items.
func (d *DB) ListInboxItemPage(ctx context.Context, archived bool, before *InboxCursor, limit int) ([]InboxItem, error) {
	condition := "archived_at IS NULL"
	if archived {
		condition = "archived_at IS NOT NULL"
	}
	var args []any
	if before != nil {
		condition += " AND (created_at, id) < (?, ?)"
		args = append(args, before.CreatedAt, before.ID)
	}
	args = append(args, limit)
	items, err := queryAll(ctx, d.reader(), scanInboxItem, `SELECT `+inboxItemColumns+` FROM inbox_item WHERE `+condition+` ORDER BY created_at DESC, id DESC LIMIT ?`, args...)
	if err != nil {
		return nil, fmt.Errorf("listing Inbox items: %w", err)
	}
	return items, nil
}

// GetInboxItem returns one item, active or archived; found is false for a missing ID.
func (d *DB) GetInboxItem(ctx context.Context, id string) (InboxItem, bool, error) {
	item, found, err := queryOne(ctx, d.reader(), scanInboxItem, `SELECT `+inboxItemColumns+` FROM inbox_item WHERE id = ?`, id)
	if err != nil {
		return InboxItem{}, false, fmt.Errorf("reading Inbox item: %w", err)
	}
	return item, found, nil
}

func (d *DB) PinInboxItem(ctx context.Context, remoteID, itemID string) error {
	_, err := d.db.ExecContext(ctx, `INSERT INTO pinned_inbox_item (remote_id, item_id, pinned_at) VALUES (?, ?, ?) ON CONFLICT(remote_id, item_id) DO NOTHING`, remoteID, itemID, time.Now().UnixMilli())
	return err
}

func (d *DB) UnpinInboxItem(ctx context.Context, remoteID, itemID string) error {
	_, err := d.db.ExecContext(ctx, `DELETE FROM pinned_inbox_item WHERE remote_id = ? AND item_id = ?`, remoteID, itemID)
	return err
}

func (d *DB) PinnedInboxItems(ctx context.Context) (map[InboxKey]int64, error) {
	return queryMap(ctx, d.reader(), func(s rowScanner) (InboxKey, int64, error) {
		var key InboxKey
		var pinnedAt int64
		err := s.Scan(&key.RemoteID, &key.ItemID, &pinnedAt)
		return key, pinnedAt, err
	}, `SELECT remote_id, item_id, pinned_at FROM pinned_inbox_item`)
}

// MarkInboxItemUnread clears the read state of an active item. Missing IDs are no-ops.
func (d *DB) MarkInboxItemUnread(ctx context.Context, id string) error {
	_, err := d.db.ExecContext(ctx, `UPDATE inbox_item SET read_at = NULL WHERE id = ? AND archived_at IS NULL`, id)
	return err
}

// MarkInboxItemRead marks an active item once. Missing or already-read IDs are no-ops.
func (d *DB) MarkInboxItemRead(ctx context.Context, id string) error {
	_, err := d.db.ExecContext(ctx, `UPDATE inbox_item SET read_at = ? WHERE id = ? AND read_at IS NULL AND archived_at IS NULL`, time.Now().UnixMilli(), id)
	if err != nil {
		return fmt.Errorf("marking Inbox item read: %w", err)
	}
	return nil
}

// RecallInboxItem archives an item once. Missing or already-archived IDs are no-ops.
func (d *DB) RecallInboxItem(ctx context.Context, id string) error {
	return d.archiveInboxItems(ctx, []string{id})
}

// ArchiveInboxItems archives the selected active items.
func (d *DB) ArchiveInboxItems(ctx context.Context, ids []string) error {
	return d.archiveInboxItems(ctx, ids)
}

func (d *DB) archiveInboxItems(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	args := make([]any, 0, len(ids)+1)
	args = append(args, time.Now().UnixMilli())
	for _, id := range ids {
		args = append(args, id)
	}
	_, err := d.db.ExecContext(ctx, `UPDATE inbox_item SET archived_at = ? WHERE archived_at IS NULL AND id IN (`+strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")+`)`, args...)
	if err != nil {
		return fmt.Errorf("archiving Inbox items: %w", err)
	}
	return nil
}

// ArchiveAllReadInboxItems archives every active item that has been read.
func (d *DB) ArchiveAllReadInboxItems(ctx context.Context) error {
	_, err := d.db.ExecContext(ctx, `UPDATE inbox_item SET archived_at = ? WHERE archived_at IS NULL AND read_at IS NOT NULL`, time.Now().UnixMilli())
	if err != nil {
		return fmt.Errorf("archiving read Inbox items: %w", err)
	}
	return nil
}

const pendingInboxPermissionsSQL = `SELECT permission_json FROM inbox_item
	WHERE archived_at IS NULL AND category='permission' AND permission_json!=''
	ORDER BY created_at DESC,id DESC`

// PendingInboxPermissions reads only actionable permission payloads. Display
// bodies and session context are not needed by the recovery sweep.
func (d *DB) PendingInboxPermissions(ctx context.Context) ([]InboxPermission, error) {
	raws, err := queryAll(ctx, d.reader(), scanScalar[string], pendingInboxPermissionsSQL)
	if err != nil {
		return nil, err
	}
	permissions := []InboxPermission{}
	for _, raw := range raws {
		var permission *InboxPermission
		if err := json.Unmarshal([]byte(raw), &permission); err != nil {
			return nil, err
		}
		if permission != nil {
			permissions = append(permissions, *permission)
		}
	}
	return permissions, nil
}
