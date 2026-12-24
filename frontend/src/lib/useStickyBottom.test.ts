// @vitest-environment jsdom
//
// Regression tests for the rAF-coalesced content-change pipeline in
// useStickyBottom.
//
// The hook observes the viewport with a MutationObserver and a
// ResizeObserver. During streaming (~30 deltas/sec), those fire
// synchronously on every DOM mutation. Without coalescing each
// invocation reads `scrollTop`/`scrollHeight`/`clientHeight`, which
// forces a synchronous layout — and dozens of forced layouts per
// second block the main thread, including click event dispatch.
// Users see this as "navigation only happens when the LLM finishes a
// complete block".
//
// The hook coalesces all observer fires into one rAF callback per
// frame: many mutations → one layout read → one scrollTo at most.
// These tests pin that contract by counting layout reads via spies on
// the viewport's scroll-related getters.

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, renderHook } from '@testing-library/react';
import { useRef, type RefObject } from 'react';
import { useStickyBottom } from './useStickyBottom';

interface FakeViewport {
  el: HTMLElement;
  setScrollTop: (value: number) => void;
  setScrollHeight: (value: number) => void;
  // Counters for the layout-forcing reads.
  scrollTopReads: number;
  scrollHeightReads: number;
  clientHeightReads: number;
  scrollToCalls: number;
}

function makeFakeViewport({
  scrollTop = 0,
  scrollHeight = 1000,
  clientHeight = 1000,
}: { scrollTop?: number; scrollHeight?: number; clientHeight?: number } = {}): FakeViewport {
  const el = document.createElement('div');
  document.body.appendChild(el);

  const fv: FakeViewport = {
    el,
    setScrollTop: (value) => { scrollTop = value; },
    setScrollHeight: (value) => { scrollHeight = value; },
    scrollTopReads: 0,
    scrollHeightReads: 0,
    clientHeightReads: 0,
    scrollToCalls: 0,
  };

  // Count getter reads — that's how we measure forced layouts.
  Object.defineProperty(el, 'scrollTop', {
    configurable: true,
    get() { fv.scrollTopReads += 1; return scrollTop; },
    set() { /* no-op for the test */ },
  });
  Object.defineProperty(el, 'scrollHeight', {
    configurable: true,
    get() { fv.scrollHeightReads += 1; return scrollHeight; },
  });
  Object.defineProperty(el, 'clientHeight', {
    configurable: true,
    get() { fv.clientHeightReads += 1; return clientHeight; },
  });
  el.scrollTo = vi.fn(({ top }: ScrollToOptions) => {
    fv.scrollToCalls += 1;
    if (top !== undefined) scrollTop = Math.max(0, Math.min(top, scrollHeight - clientHeight));
  }) as unknown as typeof el.scrollTo;
  return fv;
}

// ResizeObserver and MutationObserver stubs that expose a `trigger`
// method so tests can simulate observed mutations without involving
// jsdom's actual observer machinery (which doesn't ship in jsdom for
// ResizeObserver and is sluggish for MutationObserver in batches).
type ResizeCb = () => void;
type MutationCb = (mutations: Array<{ type: string; attributeName?: string }>) => void;

let resizeCbs: ResizeCb[] = [];
let mutationCbs: MutationCb[] = [];

class StubResizeObserver {
  cb: ResizeCb;
  constructor(cb: ResizeCb) {
    this.cb = cb;
    resizeCbs.push(cb);
  }
  observe() {}
  disconnect() {
    resizeCbs = resizeCbs.filter((c) => c !== this.cb);
  }
}

class StubMutationObserver {
  cb: MutationCb;
  constructor(cb: MutationCb) {
    this.cb = cb;
    mutationCbs.push(cb);
  }
  observe() {}
  disconnect() {
    mutationCbs = mutationCbs.filter((c) => c !== this.cb);
  }
  takeRecords() { return []; }
}

beforeEach(() => {
  resizeCbs = [];
  mutationCbs = [];
  vi.stubGlobal('ResizeObserver', StubResizeObserver);
  vi.stubGlobal('MutationObserver', StubMutationObserver);
  // Drive rAF via fake timers so tests are deterministic.
  vi.stubGlobal('requestAnimationFrame', (cb: FrameRequestCallback) => {
    return (setTimeout(() => cb(performance.now()), 16) as unknown as number);
  });
  vi.stubGlobal('cancelAnimationFrame', (handle: number) => {
    clearTimeout(handle as unknown as ReturnType<typeof setTimeout>);
  });
  vi.useFakeTimers();
});

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
  document.body.innerHTML = '';
});

function setupHook(fv: FakeViewport) {
  return renderHook(() => {
    const ref = useRef<HTMLElement | null>(fv.el);
    return useStickyBottom(ref as RefObject<HTMLElement | null>);
  });
}

describe('useStickyBottom — rAF coalescing', () => {
  it('reads layout at most once per animation frame, no matter how many mutations fire', () => {
    const fv = makeFakeViewport({ scrollTop: 950, scrollHeight: 1100, clientHeight: 1000 });
    setupHook(fv);

    // Capture the baseline reads from initial setup (the hook
    // doesn't read on mount, but the observer constructors might).
    const baselineScrollTopReads = fv.scrollTopReads;

    // Fire the resize observer 50 times within a single frame.
    for (let i = 0; i < 50; i++) resizeCbs[0]?.();
    // Fire the mutation observer 50 times in the same frame too.
    for (let i = 0; i < 50; i++) {
      mutationCbs[0]?.([{ type: 'characterData' }]);
    }

    // No frame has elapsed yet — handler must NOT have read layout
    // because the rAF hasn't fired.
    expect(fv.scrollTopReads).toBe(baselineScrollTopReads);

    // Advance one frame; the coalesced handler runs once. A content tick
    // decides from the sticky mode alone, so it costs *no* scrollTop
    // read — 100 mutations force zero position reads, not one per frame.
    vi.advanceTimersByTime(20);
    expect(fv.scrollTopReads - baselineScrollTopReads).toBe(0);
    // The scroll itself still needs the target, so scrollHeight is read.
    expect(fv.scrollHeightReads).toBeGreaterThan(0);
    expect(fv.scrollToCalls).toBe(1);
  });

  it('skips style-only mutations to avoid the library feedback loop', () => {
    const fv = makeFakeViewport({ scrollTop: 950, scrollHeight: 1100, clientHeight: 1000 });
    setupHook(fv);

    const baseline = fv.scrollTopReads;

    // Style-only mutations are filtered before scheduling rAF — no
    // frame should be scheduled at all.
    for (let i = 0; i < 50; i++) {
      mutationCbs[0]?.([{ type: 'attributes', attributeName: 'style' }]);
    }
    vi.advanceTimersByTime(50);
    expect(fv.scrollTopReads).toBe(baseline);
  });

  it('keeps following new content after a history jump clamps to the current tail', () => {
    const fv = makeFakeViewport({ scrollTop: 4000, scrollHeight: 5000, clientHeight: 1000 });
    const { result } = setupHook(fv);
    act(() => result.current.scrollToHistory(4100));

    fv.setScrollHeight(5200);
    resizeCbs[0]?.();
    act(() => vi.advanceTimersByTime(20));

    expect(fv.el.scrollTo).toHaveBeenLastCalledWith({ top: 5200, behavior: 'auto' });
    expect(fv.scrollToCalls).toBe(2);
  });

  it('does not rearm follow on the scroll event from a history jump inside the near-tail band', () => {
    const fv = makeFakeViewport({ scrollTop: 4000, scrollHeight: 5000, clientHeight: 1000 });
    const { result } = setupHook(fv);
    act(() => {
      result.current.scrollToHistory(3928);
      mutationCbs[0]?.([{ type: 'attributes', attributeName: 'class' }]);
      fv.el.dispatchEvent(new Event('scroll'));
      vi.advanceTimersByTime(20);
    });
    expect(fv.el.scrollTop).toBe(3928);

    act(() => {
      fv.setScrollTop(4000);
      fv.el.dispatchEvent(new Event('scroll'));
      fv.setScrollHeight(5200);
      resizeCbs[0]?.();
      vi.advanceTimersByTime(20);
    });
    expect(fv.el.scrollTop).toBe(4200);
  });

  it('resumes following when a history jump moves to the bottom', () => {
    const fv = makeFakeViewport({ scrollTop: 200, scrollHeight: 5000, clientHeight: 1000 });
    const { result } = setupHook(fv);
    act(() => {
      result.current.scrollToHistory(4100);
      fv.setScrollHeight(5200);
      fv.el.dispatchEvent(new Event('scroll'));
      resizeCbs[0]?.();
      vi.advanceTimersByTime(20);
    });
    expect(fv.el.scrollTop).toBe(4200);
  });

  // A wheel/touch gesture is applied on the compositor thread frames
  // before its `scroll` event is dispatched to JS. In that window the
  // geometry still reads "near the bottom", so a content tick landing
  // there used to conclude the user had not moved and scroll them back
  // down — the "it keeps yanking me to the bottom while I'm reading"
  // report. Acting on the gesture itself closes the window.
  it('disengages before an upward wheel scroll lands, so content does not chase the bottom', () => {
      const fv = makeFakeViewport({ scrollTop: 950, scrollHeight: 2000, clientHeight: 1000 });
      setupHook(fv);

      // Engaged: a content tick follows the tail.
      resizeCbs[0]?.();
      vi.advanceTimersByTime(20);
      expect(fv.scrollToCalls).toBe(1);

      // The user scrolls up. The gesture fires; the `scroll` event has
      // not been dispatched yet, so the geometry is deliberately left
      // reading near-bottom to reproduce the stale read.
      fv.el.dispatchEvent(new WheelEvent('wheel', { deltaY: -10 }));

      resizeCbs[0]?.();
      vi.advanceTimersByTime(20);

      expect(fv.scrollToCalls).toBe(1);
  });

  it.each([
    [1000, 'wheel'], [950, 'wheel'], [950, 'touch'],
  ] as const)('keeps a slow upward scroll in place after following from %i with %s', (scrollTop, input) => {
    const fv = makeFakeViewport({ scrollTop, scrollHeight: 2000 });
    setupHook(fv);
    // The browser can combine the automatic scroll and wheel movement into one event.
    resizeCbs[0]?.();
    vi.advanceTimersByTime(20);
    expect(fv.el.scrollTop).toBe(1000);
    act(() => {
      if (input === 'touch') {
        fv.el.dispatchEvent(new TouchEvent('touchstart', { touches: [{ clientY: 10 } as Touch] }));
        fv.el.dispatchEvent(new TouchEvent('touchmove', { touches: [{ clientY: 11 } as Touch] }));
      } else {
        fv.el.dispatchEvent(new WheelEvent('wheel', { deltaY: -1 }));
      }
      fv.setScrollTop(999);
      fv.el.dispatchEvent(new Event('scroll'));
      fv.setScrollHeight(2020);
      resizeCbs[0]?.();
      vi.advanceTimersByTime(20);
    });
    expect(fv.el.scrollTop).toBe(999);

    act(() => {
      fv.setScrollTop(1020);
      fv.el.dispatchEvent(new Event('scroll'));
      fv.setScrollHeight(2040);
      resizeCbs[0]?.();
      vi.advanceTimersByTime(20);
    });
    expect(fv.el.scrollTop).toBe(1040);
  });

  it('ignores gestures from an excluded subtree, so typing does not stop the follow', () => {
    // The composer renders inside the scroll container, so a pointerdown
    // on the textarea bubbles up to the viewport. Treating that as
    // "stop following" would break the ordinary act of clicking into the
    // composer to reply while the previous answer streams in.
    const fv = makeFakeViewport({ scrollTop: 950, scrollHeight: 2000, clientHeight: 1000 });
    const composer = document.createElement('div');
    composer.className = 'oc-viewport-footer';
    const textarea = document.createElement('textarea');
    composer.appendChild(textarea);
    fv.el.appendChild(composer);

    renderHook(() => {
      const ref = useRef<HTMLElement | null>(fv.el);
      return useStickyBottom(ref as RefObject<HTMLElement | null>, {
        ignoreGesturesWithin: '.oc-viewport-footer',
      });
    });

    resizeCbs[0]?.();
    vi.advanceTimersByTime(20);
    expect(fv.scrollToCalls).toBe(1);

    // Gesture from inside the composer — must not disengage.
    textarea.dispatchEvent(new Event('pointerdown', { bubbles: true }));
    resizeCbs[0]?.();
    vi.advanceTimersByTime(20);
    expect(fv.scrollToCalls).toBe(2);

    // A click on the transcript is not a scroll gesture either.
    fv.el.dispatchEvent(new Event('pointerdown'));
    resizeCbs[0]?.();
    vi.advanceTimersByTime(20);
    expect(fv.scrollToCalls).toBe(3);
  });

  it('pins an inline reply field while content streams above and below it', () => {
    const fv = makeFakeViewport({ scrollTop: 1000, scrollHeight: 2000, clientHeight: 1000 });
    const form = document.createElement('form');
    form.dataset.holdScroll = '';
    const input = form.appendChild(document.createElement('textarea'));
    fv.el.appendChild(form);
    let contentTop = 1500;
    let top = 1000;
    Object.defineProperty(fv.el, 'scrollTop', { configurable: true, get: () => top, set: (value: number) => { top = value; } });
    form.getBoundingClientRect = () => ({ top: contentTop - top }) as DOMRect;
    form.scrollIntoView = vi.fn();
    renderHook(() => useStickyBottom(useRef<HTMLElement | null>(fv.el) as RefObject<HTMLElement | null>));
    const stream = () => act(() => { mutationCbs[0]?.([{ type: 'childList' }]); vi.advanceTimersByTime(20); });

    act(() => input.focus());
    expect(fv.el.style.overflowAnchor).toBe('none');
    fv.setScrollHeight(2300);
    contentTop += 300; // the main agent wrote 300px above the card
    stream();
    expect(top).toBe(1300);
    fv.setScrollHeight(2900); // and 600px below it
    stream();
    expect(top).toBe(1300);
    expect(fv.scrollToCalls).toBe(0);

    act(() => { resizeCbs[0]?.(); vi.advanceTimersByTime(20); });
    expect(form.scrollIntoView).toHaveBeenCalledWith({ block: 'nearest' });

    // Away from the tail afterwards, so following stays off.
    act(() => input.blur());
    expect(fv.el.style.overflowAnchor).toBe('');
    stream();
    expect(fv.scrollToCalls).toBe(0);
  });

  it('follows the tail again when the reply was written there', () => {
    const fv = makeFakeViewport({ scrollTop: 1000, scrollHeight: 2000, clientHeight: 1000 });
    const input = fv.el.appendChild(document.createElement('textarea'));
    input.dataset.holdScroll = '';
    renderHook(() => useStickyBottom(useRef<HTMLElement | null>(fv.el) as RefObject<HTMLElement | null>));
    act(() => { input.focus(); input.remove(); fv.setScrollHeight(2050); });
    act(() => { mutationCbs[0]?.([{ type: 'childList' }]); vi.advanceTimersByTime(20); });
    act(() => { mutationCbs[0]?.([{ type: 'childList' }]); vi.advanceTimersByTime(20); });
    expect(fv.scrollToCalls).toBeGreaterThan(0);
  });
});
