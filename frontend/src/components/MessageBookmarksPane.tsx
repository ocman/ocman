import { useState } from 'react';
import { messageBookmarkKey, type MessageBookmark, type MessageBookmarkGroup } from '../lib/messageBookmarks';
import { IconButton } from './IconButton';
import styles from './MessageBookmarksPane.module.css';

export function MessageBookmarksPane({
  groups,
  selectedKey,
  onRemove,
  onScrollToMessage,
}: {
  groups: MessageBookmarkGroup[];
  selectedKey: string | null;
  onRemove: (bookmark: MessageBookmark) => void;
  onScrollToMessage: (bookmark: MessageBookmark) => void;
}) {
  if (groups.length === 0) {
    return <div className={styles.empty}>No bookmarked messages yet.</div>;
  }

  return (
    <div className={styles.pane}>
      <div className={styles.groups}>
        {groups.map((group) => (
          <section key={group.projectDirectory} className={styles.group}>
            <div className={styles.groupHeader}>
              <span>{group.label}</span>
              {group.current && <span className={styles.current}>Current</span>}
            </div>
            {group.bookmarks.map((bookmark) => (
              <BookmarkRow
                key={messageBookmarkKey(bookmark)}
                bookmark={bookmark}
                selectedKey={selectedKey}
                onRemove={onRemove}
                onScrollToMessage={onScrollToMessage}
              />
            ))}
          </section>
        ))}
      </div>
    </div>
  );
}

interface BookmarkRowProps {
  bookmark: MessageBookmark;
  selectedKey: string | null;
  onRemove: (bookmark: MessageBookmark) => void;
  onScrollToMessage: (bookmark: MessageBookmark) => void;
}

// Row layout:
//   - Header (meta + inline action buttons)
//   - Preview body. Collapsed by default to a short clamp; clicking
//     the row toggles expansion to show the full preview.
//   - The "go to" and "remove" buttons live inline in the header so
//     the user never needs to expand the row to act on it. Stopping
//     propagation on those buttons keeps clicks from also toggling
//     the expanded state.
function BookmarkRow({ bookmark, selectedKey, onRemove, onScrollToMessage }: BookmarkRowProps) {
  const [expanded, setExpanded] = useState(false);
  const key = messageBookmarkKey(bookmark);
  const active = key === selectedKey;

  const toggleExpanded = () => setExpanded((v) => !v);

  return (
    <div
      className={styles.row}
      role="button"
      tabIndex={0}
      aria-current={active || undefined}
      aria-expanded={expanded}
      onClick={toggleExpanded}
      onKeyDown={(e) => {
        if (e.target === e.currentTarget && (e.key === 'Enter' || e.key === ' ')) {
          e.preventDefault();
          toggleExpanded();
        }
      }}
    >
      <div className={styles.rowHeader}>
        <span className={styles.meta}>
          <span>{bookmark.role}</span>
          {bookmark.sessionTitle && <span>{bookmark.sessionTitle}</span>}
        </span>
        <span className={styles.actions}>
          <IconButton
            size="compact"
            variant="muted"
            onClick={(e) => {
              e.stopPropagation();
              onScrollToMessage(bookmark);
            }}
            label="Go to bookmark"
            icon="bi-arrow-right-circle"
          />
          <IconButton
            size="compact"
            variant="danger"
            onClick={(e) => {
              e.stopPropagation();
              onRemove(bookmark);
            }}
            label="Remove bookmark"
            icon="bi-trash"
          />
        </span>
      </div>
      <span className={styles.preview}>{bookmark.preview || 'Empty message'}</span>
    </div>
  );
}
