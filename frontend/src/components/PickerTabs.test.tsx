// @vitest-environment jsdom
import { act, render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it, vi } from 'vitest';
import { PickerTabs } from './PickerTabs';

it('switches between platform tabs and a select as the available space changes', async () => {
  const user = userEvent.setup();
  const onChange = vi.fn();
  let resize = () => {};
  const disconnect = vi.fn();
  let frames: FrameRequestCallback[] = [];
  const flushFrames = () => {
    const pending = frames;
    frames = [];
    for (const cb of pending) cb(0);
  };
  class Observer {
    constructor(callback: () => void) { resize = callback; }
    observe() {}
    disconnect = disconnect;
  }
  vi.stubGlobal('ResizeObserver', Observer);
  vi.stubGlobal('requestAnimationFrame', vi.fn((cb: FrameRequestCallback) => frames.push(cb)));
  vi.stubGlobal('cancelAnimationFrame', vi.fn((id: number) => { frames[id - 1] = () => {}; }));
  try {
    const { unmount } = render(<PickerTabs selectOnOverflow tabs={{
      label: 'Model platforms', value: 'all', onChange,
      items: [{ value: 'all', label: <span>All</span>, selectLabel: 'All platforms' }, { value: 'example', label: 'Example' }],
    }}><input aria-label="Search models" /></PickerTabs>);
    const list = screen.getByRole('tablist', { name: 'Model platforms' });
    const search = screen.getByRole('textbox', { name: 'Search models' });
    let width = 240;
    Object.defineProperties(list, { clientWidth: { get: () => width }, scrollWidth: { value: 240 } });
    search.focus();
    act(() => { width = 180; resize(); });
    expect(screen.getByRole('tablist')).toBeInTheDocument();
    act(flushFrames);
    expect(screen.queryByRole('tablist')).not.toBeInTheDocument();
    expect(search).toHaveFocus();
    await user.selectOptions(screen.getByRole('combobox', { name: 'Model platforms' }), 'Example');
    expect(onChange).toHaveBeenCalledWith('example');
    expect(screen.getByRole('combobox', { name: 'Model platforms' })).toHaveFocus();
    act(() => { width = 240; resize(); flushFrames(); });
    const allTab = screen.getByRole('tab', { name: 'All' });
    expect(allTab).toHaveFocus();
    expect(screen.queryByRole('combobox')).not.toBeInTheDocument();
    act(() => { width = 180; resize(); flushFrames(); });
    expect(screen.getByRole('combobox', { name: 'Model platforms' })).toHaveFocus();
    unmount();
    expect(disconnect).toHaveBeenCalled();
  } finally {
    vi.unstubAllGlobals();
  }
});
