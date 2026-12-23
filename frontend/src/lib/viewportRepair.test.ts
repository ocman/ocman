// @vitest-environment jsdom

import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { installViewportRepair, VIEWPORT_SETTLE_MS } from './viewportRepair';

vi.mock('./remoteLog', () => ({ remoteLog: { info: vi.fn() } }));

const ipad = { userAgent: 'Macintosh', maxTouchPoints: 5 };
let viewport: EventTarget & { offsetTop: number; height: number; scale: number };
let scrollTo: ReturnType<typeof vi.fn<() => void>>;
let uninstall: () => void;

function resume() {
  document.dispatchEvent(new Event('visibilitychange'));
  vi.advanceTimersByTime(VIEWPORT_SETTLE_MS);
}

beforeEach(() => {
  vi.useFakeTimers();
  viewport = Object.assign(new EventTarget(), { offsetTop: 0, height: window.innerHeight, scale: 1 });
  vi.stubGlobal('visualViewport', viewport);
  scrollTo = vi.fn<() => void>();
  vi.stubGlobal('scrollTo', scrollTo);
  vi.stubGlobal('scrollY', 0);
  uninstall = installViewportRepair(ipad);
});
afterEach(() => {
  uninstall();
  document.body.innerHTML = '';
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

it('resets a page left scrolled after an app switch', () => {
  vi.stubGlobal('scrollY', 180);
  resume();
  expect(scrollTo).toHaveBeenCalledExactlyOnceWith(0, 0);
});

it('resets a visual viewport left offset when the keyboard closes', () => {
  viewport.offsetTop = 24;
  viewport.dispatchEvent(new Event('resize'));
  viewport.dispatchEvent(new Event('resize'));
  vi.advanceTimersByTime(VIEWPORT_SETTLE_MS);
  expect(scrollTo).toHaveBeenCalledExactlyOnceWith(0, 0);
});

it('resets an offset that predates installation', () => {
  uninstall();
  vi.stubGlobal('scrollY', 180);
  uninstall = installViewportRepair(ipad);
  vi.advanceTimersByTime(VIEWPORT_SETTLE_MS);
  expect(scrollTo).toHaveBeenCalledExactlyOnceWith(0, 0);
});

it('leaves an aligned page alone', () => {
  resume();
  expect(scrollTo).not.toHaveBeenCalled();
});

it('leaves a pinch-zoomed page alone', () => {
  viewport.scale = 2;
  viewport.offsetTop = 100;
  resume();
  expect(scrollTo).not.toHaveBeenCalled();
});

it('does not fight an open keyboard, but recovers once it is gone', () => {
  document.body.innerHTML = '<textarea></textarea>';
  document.querySelector('textarea')!.focus();
  viewport.offsetTop = 180;
  viewport.height = window.innerHeight - 350;
  resume();
  expect(scrollTo).not.toHaveBeenCalled();

  // The field often keeps focus after iPadOS drops the keyboard.
  viewport.height = window.innerHeight;
  resume();
  expect(scrollTo).toHaveBeenCalledOnce();
});

it('stops after uninstall and never starts elsewhere', () => {
  uninstall();
  vi.stubGlobal('scrollY', 180);
  resume();
  uninstall = installViewportRepair({ userAgent: 'Macintosh', maxTouchPoints: 0 });
  resume();
  expect(scrollTo).not.toHaveBeenCalled();
});
