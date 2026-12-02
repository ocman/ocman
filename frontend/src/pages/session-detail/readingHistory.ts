import type { SessionDetail } from '../../lib/api';
import { storedMessageIds } from './sessionView';

export type ReadingSeekResult = 'found' | 'missing' | 'failed' | 'aborted';

/** Search bounded pages without mounting or retaining intermediate messages. */
export async function readHistoryPage(
  messageId: string, limit: number, signal: AbortSignal,
  fetchPage: (limit: number, offset: number) => Promise<SessionDetail>,
): Promise<Exclude<ReadingSeekResult, 'found'> | { detail: SessionDetail; nextOffset: number; anchorOffset: number }> {
  let offset = 0;
  // Only keep the previous boundary, to catch a repeated or ignored offset.
  let previousFirst: string | undefined;
  try {
    while (!signal.aborted) {
      const detail = await fetchPage(limit, offset);
      if (signal.aborted) break;
      const ids = storedMessageIds(detail);
      if (!ids.length) return 'missing';
      if (ids[0] === previousFirst) return 'failed';
      const index = ids.indexOf(messageId);
      if (index >= 0) return { detail, nextOffset: offset + ids.length, anchorOffset: offset + ids.length - 1 - index };
      offset += ids.length;
      const total = detail.totalMessages || detail.session.messageCount;
      if (total && offset >= total) return 'missing';
      previousFirst = ids[0];
    }
    return 'aborted';
  } catch {
    return signal.aborted ? 'aborted' : 'failed';
  }
}
