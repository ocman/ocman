// @vitest-environment jsdom
import { act, render } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { useRevealSetting, type RevealRequest } from './useRevealSetting';

const first: RevealRequest = { id: 'bell-sound', seq: 1 };

function Probe({ late, request = first, scrollIntoView }: { late: boolean; request?: RevealRequest; scrollIntoView?: HTMLElement['scrollIntoView'] }) {
  const found = useRevealSetting(request);
  return late ? <p>{String(found)}</p> : <div id="setting-bell-sound" ref={(row) => {
    if (row && scrollIntoView) row.scrollIntoView = scrollIntoView;
  }}>{String(found)}</div>;
}

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe('useRevealSetting', () => {

  it.each([[true, 'instant'], [false, 'smooth']])('reveals with reduced motion %s using %s scrolling', async (reduced, behavior) => {
    const matchMedia = vi.fn(() => ({ matches: reduced }));
    const scrollIntoView = vi.fn();
    vi.stubGlobal('matchMedia', matchMedia);
    render(<Probe late={false} scrollIntoView={scrollIntoView} />);
    expect(scrollIntoView).toHaveBeenCalledWith({ block: 'center', behavior });
    expect(matchMedia).toHaveBeenCalledWith('(prefers-reduced-motion: reduce)');
  });

  it('reveals again when the same setting is picked a second time', () => {
    vi.useFakeTimers();
    const { container, rerender } = render(<Probe late={false} />);
    const row = container.querySelector('#setting-bell-sound')!;
    act(() => { vi.advanceTimersByTime(2000); });
    expect(row.classList.contains('settings-row--found')).toBe(false);
    rerender(<Probe late={false} request={{ id: 'bell-sound', seq: 2 }} />);
    expect(row.classList.contains('settings-row--found')).toBe(true);
  });

});
