// useMessageBookmarks owns the per-session message-bookmark state:
// localStorage-backed bookmark list, selection, toggle/remove
// handlers, and the cross-project grouping shown in the sidebar.
// Scroll-to-bookmark state stays in SessionDetail because it must
// exist before useSession runs (it feeds protectedMessageId).
import { useState, useEffect, useMemo, useRef } from 'react';
import type { Message, Part, Session } from '../../lib/api';
import { onSessionBrowserStateAdopted } from '../../lib/sessionIdentityState';
import {
  buildMessageBookmarks,
  groupMessageBookmarks,
  loadAllMessageBookmarks,
  loadMessageBookmarks,
  messageBookmarkKey,
  saveMessageBookmarks,
  type MessageBookmark,
} from '../../lib/messageBookmarks';

interface MessageBookmarkState {
  sessionId: string | undefined;
  bookmarks: MessageBookmark[];
  selectedKey: string | null;
}

export function useMessageBookmarks({
  id,
  session,
  messages,
  parts,
  recentSessions,
}: {
  id: string | undefined;
  session: Session | null | undefined;
  messages: Message[];
  parts: Part[];
  recentSessions: Session[];
}) {
  // Keep latest conversation inputs in a ref so we only build bookmark snapshots
  // on demand when the user toggles a bookmark, rather than on every SSE frame.
  const latestRef = useRef({ id, session, messages, parts });
  useEffect(() => {
    latestRef.current = { id, session, messages, parts };
  }, [id, session, messages, parts]);

  const [messageBookmarkStorageTick, setMessageBookmarkStorageTick] = useState(0);
  const loadedMessageBookmarks = useMemo(
    () => loadMessageBookmarks(id),
    // eslint-disable-next-line react-hooks/exhaustive-deps -- messageBookmarkStorageTick invalidates localStorage reads
    [id, messageBookmarkStorageTick],
  );
  const [messageBookmarkState, setMessageBookmarkState] = useState<MessageBookmarkState>(() => ({
    sessionId: id,
    bookmarks: loadedMessageBookmarks,
    selectedKey: loadedMessageBookmarks[0] ? messageBookmarkKey(loadedMessageBookmarks[0]) : null,
  }));

  useEffect(() => onSessionBrowserStateAdopted((adoptedId) => {
    if (adoptedId !== id) return;
    const bookmarks = loadMessageBookmarks(id);
    setMessageBookmarkState((current) => ({
      sessionId: id, bookmarks,
      selectedKey: current.selectedKey || (bookmarks[0] ? messageBookmarkKey(bookmarks[0]) : null),
    }));
    setMessageBookmarkStorageTick((tick) => tick + 1);
  }), [id]);

  const activeMessageBookmarkState = messageBookmarkState.sessionId === id
    ? messageBookmarkState
    : {
      sessionId: id,
      bookmarks: loadedMessageBookmarks,
      selectedKey: loadedMessageBookmarks[0] ? messageBookmarkKey(loadedMessageBookmarks[0]) : null,
    };
  const messageBookmarks = activeMessageBookmarkState.bookmarks;
  const selectedMessageBookmarkKey = activeMessageBookmarkState.selectedKey;

  const stateForActiveSession = (state: MessageBookmarkState): MessageBookmarkState => {
    if (state.sessionId === id) return state;
    return {
      sessionId: id,
      bookmarks: loadedMessageBookmarks,
      selectedKey: loadedMessageBookmarks[0] ? messageBookmarkKey(loadedMessageBookmarks[0]) : null,
    };
  };

  useEffect(() => {
    saveMessageBookmarks(id, messageBookmarks);
  }, [id, messageBookmarks]);

  const bookmarkedMessageIds = useMemo(
    () => new Set(messageBookmarks.map((bookmark) => bookmark.id)),
    [messageBookmarks],
  );

  const handleToggleMessageBookmark = (messageId: string) => {
    setMessageBookmarkState((current) => {
      const state = stateForActiveSession(current);
      if (state.bookmarks.some((bookmark) => bookmark.id === messageId)) {
        const bookmarks = state.bookmarks.filter((bookmark) => bookmark.id !== messageId);
        return {
          ...state,
          bookmarks,
          selectedKey: state.selectedKey === messageBookmarkKey({ sessionId: state.sessionId || '', id: messageId })
            ? (bookmarks[0] ? messageBookmarkKey(bookmarks[0]) : null)
            : state.selectedKey,
        };
      }
      const { id: curId, session: curSession, messages: curMessages, parts: curParts } = latestRef.current;
      const targetMessage = curMessages.find((m) => m.id === messageId);
      if (!targetMessage) return state;
      const targetParts = curParts.filter((p) => p.messageId === messageId);
      const bookmark = buildMessageBookmarks([targetMessage], targetParts, {
        sessionId: curSession?.id ?? curId,
        directory: curSession?.directory,
        sessionTitle: curSession?.title,
      }).get(messageId);
      if (!bookmark) return state;
      return {
        ...state,
        bookmarks: [...state.bookmarks, bookmark],
        selectedKey: messageBookmarkKey(bookmark),
      };
    });
  };

  const handleRemoveMessageBookmark = (bookmark: MessageBookmark) => {
    if (bookmark.sessionId !== id) {
      const key = messageBookmarkKey(bookmark);
      const bookmarks = loadMessageBookmarks(bookmark.sessionId)
        .filter((item) => messageBookmarkKey(item) !== key);
      saveMessageBookmarks(bookmark.sessionId, bookmarks);
      setMessageBookmarkStorageTick((current) => current + 1);
      setMessageBookmarkState((current) => (
        current.selectedKey === key ? { ...current, selectedKey: null } : current
      ));
      return;
    }
    setMessageBookmarkState((current) => {
      const state = stateForActiveSession(current);
      const key = messageBookmarkKey(bookmark);
      const bookmarks = state.bookmarks.filter((item) => messageBookmarkKey(item) !== key);
      return {
        ...state,
        bookmarks,
        selectedKey: state.selectedKey === key ? (bookmarks[0] ? messageBookmarkKey(bookmarks[0]) : null) : state.selectedKey,
      };
    });
  };

  const allMessageBookmarks = useMemo(
    () => loadAllMessageBookmarks(id, messageBookmarks, messageBookmarkStorageTick),
    [id, messageBookmarks, messageBookmarkStorageTick],
  );
  const messageBookmarkGroups = useMemo(
    () => groupMessageBookmarks(
      allMessageBookmarks,
      session?.directory,
      [session, ...recentSessions].filter((s): s is Session => !!s),
    ),
    [allMessageBookmarks, session, recentSessions],
  );

  return {
    bookmarkedMessageIds,
    selectedMessageBookmarkKey,
    messageBookmarkGroups,
    handleToggleMessageBookmark,
    handleRemoveMessageBookmark,
  };
}
