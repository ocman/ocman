import type { SessionDetail } from '../../lib/api';
import { storedMessageIds } from './sessionView';

export type ReadingSeekResult = 'found' | 'missing' | 'failed' | 'aborted';
export type HistoryBoundary = { id: string; offset: number };

/** Display notices stay in the rendered page but never consume a server offset. */
export function nativeHistoryIds(detail: SessionDetail) {
  return storedMessageIds({ ...detail, messages: detail.messages?.filter(m => m.data?.role !== 'notice') });
}

/** The first stored message after a page. */
export interface NextMessage { id: string; at: number }

/** Takes the row that was read only to know what follows off the end of the page. */
function splitNext(detail: SessionDetail): { detail: SessionDetail; next?: NextMessage } {
  const id = nativeHistoryIds(detail).at(-1);
  const index = detail.messages.findIndex(m => m.id === id);
  if (!id || index < 1) return { detail };
  const messages = detail.messages.slice(0, index);
  const kept = new Set(messages.map(m => m.id));
  return { detail: { ...detail, messages, parts: detail.parts?.filter(part => kept.has(part.messageId)) },
    next: { id, at: detail.messages[index].timeCreated } };
}

/** Use the last known offset, but never accept a page without the boundary. A
 *  forward page says what comes `next`, unless it reaches the end. */
export async function readAdjacentHistory(
  id: string, pageSize: number, forward: boolean, hint: HistoryBoundary | undefined,
  signal: AbortSignal, fetchPage: (limit: number, offset: number) => Promise<SessionDetail>,
) {
  const read = async (anchorOffset: number) => {
    const count = forward ? Math.min(pageSize, anchorOffset) : pageSize;
    const offset = forward ? anchorOffset - count : anchorOffset;
    const more = forward && offset > 0 ? 1 : 0;
    const read = await fetchPage(count + 1 + more, offset - more);
    const { detail, next } = more ? splitNext(read) : { detail: read, next: undefined };
    const ids = nativeHistoryIds(detail);
    return (forward ? ids[0] : ids.at(-1)) === id ? { detail, offset, next } : null;
  };
  if (hint?.id === id) {
    const page = await read(hint.offset);
    if (signal.aborted) return null;
    if (page) return page;
  }
  const located = await readHistoryPage(id, pageSize, signal, fetchPage);
  if (located === 'aborted' || signal.aborted) return null;
  if (typeof located === 'string' || located.anchorOffset == null) throw new Error('Could not locate the history boundary');
  const page = await read(located.anchorOffset);
  if (signal.aborted) return null;
  if (!page) throw new Error('History moved while loading messages');
  return page;
}

/** Search bounded pages without mounting or retaining intermediate messages. A
 *  time finds the page that was current then, or the oldest one. `nextAt` is when
 *  the first message after the page was sent, `start` that nothing precedes it. */
export async function readHistoryPage(
  target: string | { at: number }, limit: number, signal: AbortSignal,
  fetchPage: (limit: number, offset: number) => Promise<SessionDetail>,
): Promise<Exclude<ReadingSeekResult, 'found'> | { detail: SessionDetail; nextOffset: number; anchorOffset: number | null; nextAt?: number; start: boolean }> {
  let offset = 0;
  // Only keep the previous boundary, to catch a repeated or ignored offset.
  let previousFirst: string | undefined, nextAt: number | undefined;
  try {
    while (!signal.aborted) {
      const detail = await fetchPage(limit, offset);
      if (signal.aborted) break;
      const ids = nativeHistoryIds(detail);
      // The first visible row can be a persisted notice with no native offset.
      const total = detail.totalMessages || detail.session.messageCount;
      const messageId = typeof target === 'string' ? target
        : detail.messages.find(m => m.id === ids[0] && (m.timeCreated <= target.at || offset + ids.length >= total))?.id;
      if (messageId && storedMessageIds(detail).includes(messageId)) {
        const index = ids.indexOf(messageId);
        return { detail, nextOffset: offset + ids.length, anchorOffset: index < 0 ? null : offset + ids.length - 1 - index,
          nextAt, start: !!total && offset + ids.length >= total };
      }
      if (!ids.length) return 'missing';
      if (ids[0] === previousFirst) return 'failed';
      offset += ids.length;
      if (total && offset >= total) return 'missing';
      previousFirst = ids[0];
      nextAt = detail.messages.find(m => m.id === ids[0])?.timeCreated;
    }
    return 'aborted';
  } catch {
    return signal.aborted ? 'aborted' : 'failed';
  }
}
