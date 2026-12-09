package state

import (
	"context"
	"errors"
	"fmt"
)

// ErrInboxArchiveTooLarge marks an owner whose version cannot page its
// archive and whose archive no longer fits in one reply.
var ErrInboxArchiveTooLarge = errors.New("owner cannot page its Inbox archive")

// ErrInboxItemLookupUnsupported marks an owner too old to read one item by ID.
var ErrInboxItemLookupUnsupported = errors.New("owner cannot read a single Inbox item")

// ArchiveCursor is the last archived item already listed, by archive time.
type ArchiveCursor struct {
	ArchivedAt int64  `json:"archivedAt"`
	ID         string `json:"id"`
}

// Before reports whether item sorts after the cursor, most recently archived first.
func (c *ArchiveCursor) Before(item InboxItem) bool {
	return c == nil || item.ArchivedAt < c.ArchivedAt || item.ArchivedAt == c.ArchivedAt && item.ID < c.ID
}

// ListArchivedInboxPage returns up to limit archived items after the cursor,
// most recently archived first. Archiving happens once, so new rows only ever
// appear at the start of this order.
func (d *DB) ListArchivedInboxPage(ctx context.Context, before *ArchiveCursor, limit int) ([]InboxItem, error) {
	condition := "archived_at IS NOT NULL"
	var args []any
	if before != nil {
		condition += " AND (archived_at, id) < (?, ?)"
		args = append(args, before.ArchivedAt, before.ID)
	}
	args = append(args, limit)
	rows, err := d.reader().QueryContext(ctx, `SELECT `+inboxItemColumns+` FROM inbox_item WHERE `+condition+` ORDER BY archived_at DESC, id DESC LIMIT ?`, args...)
	if err != nil {
		return nil, fmt.Errorf("listing archived Inbox items: %w", err)
	}
	defer rows.Close()
	var items []InboxItem
	for rows.Next() {
		item, err := scanInboxItem(rows)
		if err != nil {
			return nil, fmt.Errorf("scanning archived Inbox item: %w", err)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reading archived Inbox items: %w", err)
	}
	return items, nil
}
