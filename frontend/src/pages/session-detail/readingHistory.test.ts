// @vitest-environment jsdom
import { expect, it, vi } from 'vitest';
import type { SessionDetail } from '../../lib/api';
import { readAdjacentHistory, readHistoryPage } from './readingHistory';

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

it('finds the first older anchor when a full page ends with a notice', async () => {
  const rows = Array.from({ length: 31 }, (_, i) => ({ id: String(i), data: { role: 'user' } }));
  const fetchPage = async (limit: number, offset: number) => {
    const end = rows.length - offset;
    const messages = rows.slice(Math.max(0, end - limit), end);
    if (!offset) messages.push({ id: 'failure', data: { role: 'notice' } });
    return { messages, totalMessages: rows.length } as SessionDetail;
  };
  const signal = new AbortController().signal;
  expect(await readHistoryPage('0', 30, signal, fetchPage)).toMatchObject({ anchorOffset: 30, nextOffset: 31 });
  const older = await readAdjacentHistory('30', 30, false, { id: '30', offset: 0 }, signal, fetchPage);
  expect(older?.offset).toBe(0);
});

it.each([[450, 450], [5_000, 570], [-1, 0]])('finds the page that was current at %d', async (at, first) => {
  const rows = Array.from({ length: 600 }, (_, i) => ({ id: String(i), timeCreated: i, data: { role: 'user' } }));
  const fetchPage = vi.fn(async (limit: number, offset: number) => {
    const end = rows.length - offset;
    return { messages: rows.slice(Math.max(0, end - limit), end), totalMessages: rows.length } as SessionDetail;
  });
  const found = await readHistoryPage({ at }, 30, new AbortController().signal, fetchPage);
  if (typeof found === 'string') throw new Error(found);
  expect(found.detail.messages.map(m => Number(m.id))).toEqual(Array.from({ length: 30 }, (_, i) => first + i));
  expect(fetchPage.mock.calls.every(([limit]) => limit === 30)).toBe(true);
});
