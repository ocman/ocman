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
