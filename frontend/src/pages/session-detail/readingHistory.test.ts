// @vitest-environment jsdom
import { expect, it, vi } from 'vitest';
import type { SessionDetail } from '../../lib/api';
import { readHistoryPage } from './readingHistory';

function page(ids: string[], totalMessages = 0, composedMessageIds: string[] = []) {
  return {
    session: { messageCount: totalMessages }, totalMessages, messages: ids.map(id => ({ id })),
    stream: { composedMessageIds },
  } as SessionDetail;
}

it('pages past the retained window and counts only stored messages', async () => {
  const fetchPage = vi.fn(async (_limit: number, offset: number) => {
    if (offset >= 240) return page(['target'], 241);
    const ids = Array.from({ length: 30 }, (_, i) => `message-${offset + i}`);
    return page(offset === 0 ? [...ids, 'live'] : ids, 241, ['live']);
  });
  const result = await readHistoryPage('target', 30, new AbortController().signal, fetchPage);
  expect(result).toEqual({ detail: page(['target'], 241), nextOffset: 241, anchorOffset: 240 });
  expect(fetchPage.mock.calls.map(([, offset]) => offset)).toEqual([0, 30, 60, 90, 120, 150, 180, 210, 240]);
});

it('distinguishes failure, exhaustion and cancellation', async () => {
  const controller = new AbortController();
  const seek = (fetchPage: () => Promise<SessionDetail>) => readHistoryPage('missing', 30, controller.signal, fetchPage);
  await expect(seek(async () => page(['other'], 1))).resolves.toBe('missing');
  await expect(seek(async () => page([]))).resolves.toBe('missing');
  await expect(seek(async () => page(['repeated']))).resolves.toBe('failed');
  await expect(seek(async () => { throw new Error('offline'); })).resolves.toBe('failed');
  await expect(seek(async () => { controller.abort(); return page(['other']); })).resolves.toBe('aborted');
  const notCalled = vi.fn();
  await expect(seek(notCalled)).resolves.toBe('aborted');
  expect(notCalled).not.toHaveBeenCalled();
});
