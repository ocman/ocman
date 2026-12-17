// @vitest-environment jsdom
import { act, renderHook } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { useThreadReadingPosition } from './useThreadReadingPosition';

const frames = new Map<number, FrameRequestCallback>();
let nextFrame = 0;
beforeEach(() => {
  frames.clear();
  vi.stubGlobal('requestAnimationFrame', (cb: FrameRequestCallback) => { frames.set(++nextFrame, cb); return nextFrame; });
  vi.stubGlobal('cancelAnimationFrame', (id: number) => frames.delete(id));
});
afterEach(() => vi.unstubAllGlobals());

function paint() {
  const pending = [...frames.values()];
  frames.clear();
  act(() => pending.forEach(cb => cb(0)));
}

function thread(threadKey: string, messageTop?: number) {
  const viewport = document.createElement('div');
  Object.defineProperties(viewport, { clientHeight: { value: 500 }, scrollHeight: { value: 2000 } });
  vi.spyOn(viewport, 'getBoundingClientRect').mockReturnValue({ top: 20, bottom: 520 } as DOMRect);
  const addMessage = (top: number, current = true, height = 80) => {
    const row = document.createElement('div');
    row.dataset.messageId = 'reading';
    const rect = () => ({ top: top - viewport.scrollTop, bottom: top - viewport.scrollTop + height, height }) as DOMRect;
    vi.spyOn(row, 'getBoundingClientRect').mockImplementation(rect);
    vi.spyOn(row, 'getClientRects').mockImplementation(() => [rect()] as unknown as DOMRectList);
    viewport.append(row);
    if (current) markWindow();
    return row;
  };
  const markWindow = () => {
    const marker = document.createElement('span');
    marker.dataset.readingWindow = 'reading';
    viewport.append(marker);
  };
  if (messageTop !== undefined) addMessage(messageTop);
  const seek = vi.fn<NonNullable<Parameters<typeof useThreadReadingPosition>[1]['seek']>>();
  seek.mockResolvedValue('found');
  const ref = { current: viewport };
  return { viewport, seek, addMessage, markWindow, ...renderHook(
    ({ seeker }) => useThreadReadingPosition(ref, { threadKey, seek: seeker }),
    { initialProps: { seeker: seek } },
  ) };
}

function leaveWhileReading(key: string) {
  const original = thread(key, 180);
  original.viewport.scrollTop = 140;
  act(() => original.viewport.dispatchEvent(new Event('scroll')));
  original.unmount();
}

it('seeks to the saved message and restores its viewport offset, then follows the tail on a later revisit', async () => {
  leaveWhileReading('paged');
  const h = thread('paged');
  expect(h.result.current).toMatchObject({ restoring: true, startAtTail: false });
  paint();
  expect(h.seek).toHaveBeenCalledWith('reading', expect.any(AbortSignal));
  await act(async () => h.addMessage(340));
  paint();
  paint();
  expect(h.viewport.scrollTop).toBe(300);
  expect(h.result.current.restoring).toBe(false);
  h.viewport.scrollTop = 1500;
  act(() => h.viewport.dispatchEvent(new Event('scroll')));
  h.unmount();
  expect(thread('paged').result.current.startAtTail).toBe(true);
});

it('leaves the reader at the tail only after the history search is exhausted', async () => {
  leaveWhileReading('missing');
  const h = thread('missing');
  h.seek.mockResolvedValue('missing');
  await act(async () => paint());
  expect(h.seek).toHaveBeenCalledOnce();
  expect(h.viewport.scrollTop).toBe(2000);
  expect(h.result.current.restoring).toBe(false);
});

it.each([{ open: false, scrollTop: 320 }, { open: true, scrollTop: 540 }])('restores a position inside handoff history when open=$open', ({ open, scrollTop }) => {
  const key = `expanded-handoff-${open}`;
  const original = thread(key);
  const row = original.addMessage(180, true, 700);
  row.innerHTML = '<details class="oc-handoff-details" open><summary>Earlier conversation</summary><div>History</div></details>';
  vi.spyOn(row.querySelector('div')!, 'getBoundingClientRect').mockReturnValue({ top: -170, bottom: 450 } as DOMRect);
  original.viewport.scrollTop = 380;
  act(() => original.viewport.dispatchEvent(new Event('scroll')));
  original.unmount();

  const reopened = thread(key);
  reopened.addMessage(340, true, open ? 700 : 80).innerHTML = `<details class="oc-handoff-details"${open ? ' open' : ''}><summary>Earlier conversation</summary><div>History</div></details>`;
  paint();
  expect(reopened.viewport.scrollTop).toBe(scrollTop);
  expect(reopened.result.current.restoring).toBe(false);
});

it('keeps the same position in the request when history above it collapses', () => {
  const original = thread('handoff-request');
  const row = original.addMessage(180, true, 780);
  row.innerHTML = '<details class="oc-handoff-details" open><summary>Earlier conversation</summary><div>History</div></details><div data-handoff-request>Request</div>';
  vi.spyOn(row.querySelector('details > div')!, 'getBoundingClientRect').mockReturnValue({ top: -520, bottom: -16 } as DOMRect);
  vi.spyOn(row.querySelector('[data-handoff-request]')!, 'getBoundingClientRect').mockReturnValue({ top: 0 } as DOMRect);
  original.viewport.scrollTop = 740;
  act(() => original.viewport.dispatchEvent(new Event('scroll')));
  original.unmount();

  const reopened = thread('handoff-request');
  const collapsed = reopened.addMessage(340, true, 140);
  collapsed.innerHTML = '<details class="oc-handoff-details"><summary>Earlier conversation</summary><div>History</div></details><div data-handoff-request>Request</div>';
  vi.spyOn(collapsed.querySelector('[data-handoff-request]')!, 'getBoundingClientRect').mockReturnValue({ top: 400 } as DOMRect);
  paint();
  expect(reopened.viewport.scrollTop).toBe(400);
  expect(reopened.result.current.restoring).toBe(false);
});

it('keeps the anchor after a failed history request and retries it on demand', async () => {
  leaveWhileReading('retry');
  const h = thread('retry');
  h.seek.mockResolvedValueOnce('failed');
  await act(async () => paint());
  expect(h.result.current.failed).toBe(true);
  expect(h.viewport.scrollTop).toBe(0);
  h.seek.mockImplementationOnce(async () => { h.addMessage(340); return 'found'; });
  act(() => h.result.current.retry());
  await act(async () => paint());
  paint();
  paint();
  expect(h.seek).toHaveBeenCalledTimes(2);
  expect(h.viewport.scrollTop).toBe(300);
});

it('does not jump after the reader scrolls during a restore', async () => {
  leaveWhileReading('cancel');
  const h = thread('cancel');
  paint();
  act(() => h.viewport.dispatchEvent(new WheelEvent('wheel')));
  await act(async () => h.addMessage(340));
  paint();
  expect(h.viewport.scrollTop).toBe(0);
  expect(h.result.current.restoring).toBe(false);
});

it('releases ordinary paging if the stored row cannot be rendered', async () => {
  leaveWhileReading('hidden');
  const h = thread('hidden');
  await act(async () => paint());
  paint();
  paint();
  expect(h.result.current.restoring).toBe(true);
  await act(async () => h.markWindow());
  paint();
  expect(h.result.current.restoring).toBe(false);
});

it('retries the same anchor when a replacement supersedes the fetched window', async () => {
  leaveWhileReading('superseded');
  const h = thread('superseded');
  await act(async () => paint());
  expect(h.result.current.restoring).toBe(true);

  // React can still be showing the previous runtime's row after replacement.
  h.addMessage(340, false);
  const nextSeek = vi.fn<typeof h.seek>().mockResolvedValue('found');
  h.rerender({ seeker: nextSeek });
  await act(async () => paint());
  expect(h.viewport.scrollTop).toBe(0);
  expect(nextSeek).toHaveBeenCalledWith('reading', expect.any(AbortSignal));
  await act(async () => h.markWindow());
  paint();
  expect(h.viewport.scrollTop).toBe(300);
  expect(h.result.current.restoring).toBe(false);
});

it('waits for the fetched page to render even if the request finishes several frames earlier', async () => {
  leaveWhileReading('delayed-render');
  const h = thread('delayed-render');
  await act(async () => paint());
  for (let frame = 0; frame < 5; frame++) paint();
  expect(h.result.current.restoring).toBe(true);
  await act(async () => h.addMessage(340));
  paint();
  expect(h.viewport.scrollTop).toBe(300);
  expect(h.result.current.restoring).toBe(false);
});
