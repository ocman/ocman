// @vitest-environment jsdom
import { fireEvent, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { makeSession, makeSessionDetail, renderSessionPage } from './harness';

beforeEach(() => {
  HTMLElement.prototype.scrollTo = vi.fn(function (this: HTMLElement, options: ScrollToOptions) {
    this.scrollTop = options.top ?? 0;
  }) as typeof HTMLElement.prototype.scrollTo;
  HTMLElement.prototype.scrollIntoView = vi.fn();
  vi.spyOn(HTMLElement.prototype, 'scrollHeight', 'get').mockReturnValue(2000);
  vi.spyOn(HTMLElement.prototype, 'clientHeight', 'get').mockReturnValue(500);
});

afterEach(() => vi.restoreAllMocks());

it.each(['current', 'other'])('only explicitly jumps to the tail when reselecting the active row (%s)', async (target) => {
  const current = makeSession({ id: 'sess_1', title: 'Current session' });
  const other = makeSession({ id: 'sess_2', title: 'Other session' });
  const page = renderSessionPage({
    sessionId: current.id,
    detail: makeSessionDetail(current),
    sessions: [current, other],
    realAssistantThread: true,
    apiOverrides: { session: vi.fn(async (id: string) => makeSessionDetail(id === current.id ? current : other)) },
  });
  try {
    const viewport = await screen.findByTestId('conversation-viewport');
    fireEvent.wheel(viewport, { deltaY: -100 });
    viewport.scrollTop = 100;
    fireEvent.scroll(viewport);
    vi.mocked(HTMLElement.prototype.scrollTo).mockClear();

    fireEvent.click(await screen.findByText(target === 'current' ? 'Current session' : 'Other session'));

    if (target === 'current') {
      await waitFor(() => expect(HTMLElement.prototype.scrollTo).toHaveBeenCalledWith({ top: 2000, behavior: 'auto' }));
      expect(viewport.scrollTop).toBe(2000);
    } else {
      await waitFor(() => expect(screen.getByTestId('conversation-viewport')).not.toBe(viewport));
      expect(HTMLElement.prototype.scrollTo).not.toHaveBeenCalled();
    }
    const opened = screen.getByTestId('conversation-viewport');
    // The opened viewport can be in the DOM before its scroll listeners are attached,
    // which would lose a single gesture. Scroll until the thread responds.
    await waitFor(() => {
      fireEvent.wheel(opened, { deltaY: -100 });
      opened.scrollTop = 100;
      fireEvent.scroll(opened);
      expect(screen.getByTestId('scroll-to-bottom')).toBeInTheDocument();
    });
    expect(opened.scrollTop).toBe(100);
  } finally {
    page.result.unmount();
  }
});
