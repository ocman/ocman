// @vitest-environment jsdom
import { act, render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it, vi } from 'vitest';
import { SearchSelect } from './SearchSelect';

it('dismisses the floating menu and focuses its dialog when the anchor scrolls out of view', async () => {
  const user = userEvent.setup();
  let visible = (_isIntersecting: boolean) => {};
  const disconnect = vi.fn();
  class Observer {
    constructor(callback: IntersectionObserverCallback) {
      visible = (isIntersecting) => callback([{ isIntersecting } as IntersectionObserverEntry], this as unknown as IntersectionObserver);
    }
    observe() {}
    disconnect = disconnect;
  }
  vi.stubGlobal('IntersectionObserver', Observer);
  try {
    render(<div role="dialog" tabIndex={-1}>
      <SearchSelect floating value="" options={[{ value: 'a', label: 'A' }]} ariaLabel="Pick" placeholder="Pick" searchLabel="Search" onChange={vi.fn()} />
    </div>);
    await user.click(screen.getByRole('combobox'));
    act(() => visible(true));
    expect(screen.getByRole('textbox')).toHaveFocus();
    act(() => visible(false));
    expect(screen.queryByRole('listbox')).not.toBeInTheDocument();
    expect(screen.getByRole('dialog')).toHaveFocus();
    expect(disconnect).toHaveBeenCalled();
  } finally {
    vi.unstubAllGlobals();
  }
});

it('consumes picker Escape and prevents search Enter from submitting its form', async () => {
  const user = userEvent.setup();
  const submit = vi.fn((event) => event.preventDefault());
  const escape = vi.fn();
  render(<form onSubmit={submit} onKeyDown={(event) => { if (event.key === 'Escape') escape(); }}>
    <SearchSelect value="a" options={[{ value: 'a', label: 'A' }]} ariaLabel="Pick" placeholder="Pick" searchLabel="Search" onChange={vi.fn()} />
    <button type="submit">Submit</button>
  </form>);
  await user.click(screen.getByRole('combobox'));
  await user.type(screen.getByRole('textbox'), 'a{Enter}');
  expect(submit).not.toHaveBeenCalled();
  await user.keyboard('{Escape}');
  expect(escape).not.toHaveBeenCalled();
  expect(screen.queryByRole('listbox')).not.toBeInTheDocument();
  expect(screen.getByRole('combobox')).toHaveFocus();
  await user.keyboard('{Escape}');
  expect(escape).toHaveBeenCalledOnce();
});

it('renders custom labels while searching and selecting by the full project path', async () => {
  const user = userEvent.setup();
  const onChange = vi.fn();
  const path = '/home/user/projects/ocman';
  render(<SearchSelect
    value={path}
    options={[{ value: path, label: path, displayLabel: <span title={path}>ocman</span> }]}
    ariaLabel="Project"
    placeholder="Choose project"
    searchLabel="Search projects"
    onChange={onChange}
  />);

  expect(screen.getByRole('combobox')).toHaveTextContent('ocman');
  expect(screen.getByTitle(path)).toHaveTextContent('ocman');
  await user.click(screen.getByRole('combobox'));
  await user.type(screen.getByRole('textbox'), '/home/user/projects');
  await user.click(screen.getByRole('option', { name: 'ocman' }));
  expect(onChange).toHaveBeenCalledWith(path);
});

it('caps rendered options so huge catalogs open instantly', async () => {
  const user = userEvent.setup();
  const options = Array.from({ length: 1000 }, (_, i) => ({ value: `p/m${i}`, label: `p/m${i}` }));
  render(<SearchSelect value="" options={options} ariaLabel="Model" placeholder="Model" searchLabel="Search" onChange={vi.fn()} />);
  await user.click(screen.getByRole('combobox'));
  expect(screen.getAllByRole('option')).toHaveLength(200);
  expect(screen.getByText('Type to search 800 more…')).toBeInTheDocument();
  await user.type(screen.getByRole('textbox'), 'm999');
  expect(screen.getByRole('option', { name: 'p/m999' })).toBeInTheDocument();
});

it('closes an open menu when disabled, and keeps it closed after re-enabling', async () => {
  const user = userEvent.setup();
  const onChange = vi.fn();
  const props = { value: 'a', options: [{ value: 'a', label: 'A' }, { value: 'b', label: 'B' }], ariaLabel: 'Pick', placeholder: 'Pick', searchLabel: 'Search', onChange };
  const { rerender } = render(<SearchSelect {...props} />);
  await user.click(screen.getByRole('combobox'));
  const option = screen.getByRole('option', { name: 'B' });
  rerender(<SearchSelect {...props} disabled />);
  expect(screen.queryByRole('option')).not.toBeInTheDocument();
  expect(screen.getByRole('combobox')).toHaveAttribute('aria-expanded', 'false');
  option.click();
  expect(onChange).not.toHaveBeenCalled();
  rerender(<SearchSelect {...props} />);
  expect(screen.queryByRole('option')).not.toBeInTheDocument();
});

it('defers ResizeObserver menu positioning to the next animation frame', async () => {
  const user = userEvent.setup();
  let resize = () => {};
  let frames: FrameRequestCallback[] = [];
  const flushFrames = () => {
    const pending = frames;
    frames = [];
    for (const cb of pending) cb(0);
  };
  vi.stubGlobal('ResizeObserver', class {
    constructor(callback: () => void) { resize = callback; }
    observe() {}
    disconnect() {}
  });
  vi.stubGlobal('requestAnimationFrame', vi.fn((cb: FrameRequestCallback) => frames.push(cb)));
  vi.stubGlobal('cancelAnimationFrame', vi.fn((id: number) => { frames[id - 1] = () => {}; }));
  try {
    const { unmount } = render(
      <SearchSelect value="a" options={[{ value: 'a', label: 'A' }]} ariaLabel="Pick" placeholder="Pick" searchLabel="Search" onChange={vi.fn()} />,
    );
    await user.click(screen.getByRole('combobox'));
    const panel = screen.getByRole('listbox').parentElement as HTMLElement;
    const setProperty = vi.spyOn(panel.style, 'setProperty');
    act(() => { resize(); resize(); });
    expect(setProperty).not.toHaveBeenCalled();
    act(flushFrames);
    expect(setProperty).toHaveBeenCalledTimes(1);
    act(() => resize());
    unmount();
    act(flushFrames);
    expect(setProperty).toHaveBeenCalledTimes(1);
  } finally {
    vi.unstubAllGlobals();
  }
});
