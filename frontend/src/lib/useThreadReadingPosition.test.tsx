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
  const addMessage = (top: number) => {
    const row = document.createElement('div');
    row.dataset.messageId = 'reading';
    const rect = () => ({ top: top - viewport.scrollTop, bottom: top - viewport.scrollTop + 80, height: 80 }) as DOMRect;
    vi.spyOn(row, 'getBoundingClientRect').mockImplementation(rect);
    vi.spyOn(row, 'getClientRects').mockImplementation(() => [rect()] as unknown as DOMRectList);
    viewport.append(row);
  };
  if (messageTop !== undefined) addMessage(messageTop);
  const onLoadMore = vi.fn();
  const ref = { current: viewport };
  return { viewport, onLoadMore, addMessage, ...renderHook(({ oldestMessageId, loadingMore }) => useThreadReadingPosition(ref, {
    threadKey, oldestMessageId, hasMore: true, loadingMore, onLoadMore,
  }), { initialProps: { oldestMessageId: 'recent', loadingMore: false } }) };
}

function leaveWhileReading(key: string) {
  const original = thread(key, 180);
  original.viewport.scrollTop = 140;
  act(() => original.viewport.dispatchEvent(new Event('scroll')));
  original.unmount();
}

it('pages to the saved message and restores its viewport offset, then follows the tail on a later revisit', () => {
  leaveWhileReading('paged');
  const h = thread('paged');
  expect(h.result.current).toEqual({ restoring: true, startAtTail: false });
  paint();
  expect(h.onLoadMore).toHaveBeenCalledOnce();
  h.rerender({ oldestMessageId: 'recent', loadingMore: true });
  paint();
  expect(h.onLoadMore).toHaveBeenCalledOnce();
  h.addMessage(340);
  h.rerender({ oldestMessageId: 'earlier', loadingMore: false });
  paint();
  expect(h.viewport.scrollTop).toBe(300);
  expect(h.result.current.restoring).toBe(false);
  h.viewport.scrollTop = 1500;
  act(() => h.viewport.dispatchEvent(new Event('scroll')));
  h.unmount();
  expect(thread('paged').result.current.startAtTail).toBe(true);
});

it('leaves the reader at the tail if pagination makes no progress', () => {
  leaveWhileReading('missing');
  const h = thread('missing');
  paint();
  h.rerender({ oldestMessageId: 'recent', loadingMore: true });
  h.rerender({ oldestMessageId: 'recent', loadingMore: false });
  paint();
  expect(h.onLoadMore).toHaveBeenCalledOnce();
  expect(h.viewport.scrollTop).toBe(2000);
  expect(h.result.current.restoring).toBe(false);
});

it('does not jump after the reader scrolls during a restore', () => {
  leaveWhileReading('cancel');
  const h = thread('cancel');
  paint();
  act(() => h.viewport.dispatchEvent(new WheelEvent('wheel')));
  h.addMessage(340);
  h.rerender({ oldestMessageId: 'earlier', loadingMore: false });
  paint();
  expect(h.viewport.scrollTop).toBe(0);
  expect(h.result.current.restoring).toBe(false);
});
