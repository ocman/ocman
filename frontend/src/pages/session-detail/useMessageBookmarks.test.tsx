// @vitest-environment jsdom
import { act, renderHook } from '@testing-library/react';
import { beforeEach, describe, expect, it } from 'vitest';
import type { Message, Part, Session } from '../../lib/api';
import { useMessageBookmarks } from './useMessageBookmarks';

const session = { id: 's', directory: '/repo', title: 'Session' } as Session;
const recentSessions: Session[] = [];
const message = (id: string) => ({ id, sessionId: 's', timeCreated: 1, data: { role: 'user' } }) as Message;
const part = (messageId: string) => ({ id: `${messageId}-p`, messageId, sessionId: 's', data: { type: 'text', text: messageId } }) as Part;

function renderBookmarks() {
  return renderHook(({ ids }) => useMessageBookmarks({
    id: 's', session, messages: ids.map(message), parts: ids.map(part), recentSessions,
  }), { initialProps: { ids: ['m1'] } });
}

describe('useMessageBookmarks', () => {
  beforeEach(() => localStorage.clear());

  // Every message's bookmark button re-renders when the handler changes. Relies
  // on the React Compiler, which vitest.config.ts enables for the hook.
  it('keeps the toggle handler while messages stream in, and bookmarks the latest message', () => {
    const { result, rerender } = renderBookmarks();
    const toggle = result.current.handleToggleMessageBookmark;

    rerender({ ids: ['m1', 'm2'] });
    expect(result.current.handleToggleMessageBookmark).toBe(toggle);

    act(() => toggle('m2'));
    expect(result.current.bookmarkedMessageIds).toEqual(new Set(['m2']));
    act(() => toggle('m2'));
    expect(result.current.bookmarkedMessageIds).toEqual(new Set());
  });

  it('drops a bookmark removed from another session', () => {
    localStorage.setItem('ocman:message-bookmarks:other', JSON.stringify([{ id: 'x', sessionId: 'other' }]));
    const { result } = renderBookmarks();
    const [bookmark] = result.current.messageBookmarkGroups.flatMap((group) => group.bookmarks);
    expect(bookmark?.id).toBe('x');

    act(() => result.current.handleRemoveMessageBookmark(bookmark));
    expect(result.current.messageBookmarkGroups.flatMap((group) => group.bookmarks)).toEqual([]);
  });
});
