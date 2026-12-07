// @vitest-environment jsdom
import { act, fireEvent, render, screen } from '@testing-library/react';
import { MemoryRouter, useLocation } from 'react-router-dom';
import { expect, it, vi } from 'vitest';
import { GlobalHotkeys } from './App';
import { queryClient } from './lib/queryClient';
import { KEYBINDINGS_QUERY_KEY } from './lib/keybindings';
import { useUiStore } from './lib/uiStore';
import { useApiStore } from './lib/apiStore';
import { api } from './lib/api';

vi.mock('./components/CommandPalette', () => ({ CommandPalette: () => null }));
vi.mock('./components/WorktreeFormModal', () => ({ WorktreeFormModal: () => null }));
vi.mock('./components/KeyboardShortcutsDialog', () => ({ KeyboardShortcutsDialog: () => null }));

function bindings() {
  queryClient.setQueryData(KEYBINDINGS_QUERY_KEY, {
    'site.scroll-down': [{ code: 'KeyD', alt: true }],
    'site.scroll-up': [{ code: 'KeyU', alt: true }],
  });
}

it('keeps scroll direction attached to the action when physical keys change', () => {
  bindings();
  render(<MemoryRouter><GlobalHotkeys /><div data-testid="scroller" tabIndex={0} style={{ overflowY: 'auto' }} /></MemoryRouter>);
  const scroller = screen.getByTestId('scroller');
  Object.defineProperties(scroller, { clientHeight: { value: 400 }, scrollHeight: { value: 2000 } });
  const scroll = vi.fn();
  scroller.scrollBy = scroll;
  scroller.focus();
  fireEvent.keyDown(scroller, { code: 'KeyD', altKey: true });
  fireEvent.keyDown(scroller, { code: 'KeyU', altKey: true });
  fireEvent.keyDown(scroller, { code: 'ArrowDown', altKey: true });
  expect(scroll.mock.calls).toEqual([
    [{ top: 200, behavior: 'smooth' }],
    [{ top: -200, behavior: 'smooth' }],
  ]);
});

it('uses the conversation viewport when focus is outside a scrolling element', () => {
  bindings();
  render(<MemoryRouter><GlobalHotkeys /><div className="oc-thread-viewport" data-testid="thread" /></MemoryRouter>);
  const thread = screen.getByTestId('thread');
  Object.defineProperty(thread, 'clientHeight', { value: 300 });
  const scroll = vi.fn();
  thread.scrollBy = scroll;
  fireEvent.keyDown(window, { code: 'KeyD', altKey: true });
  expect(scroll).toHaveBeenCalledExactlyOnceWith({ top: 150, behavior: 'smooth' });
});

it('opens each deferred palette mode from the same mounted shortcut dispatcher', async () => {
  queryClient.setQueryData(KEYBINDINGS_QUERY_KEY, {
    'site.command-palette': [{ code: 'KeyC', alt: true }],
    'site.search-palette': [{ code: 'KeyF', alt: true }],
    'site.project-palette': [{ code: 'KeyP', alt: true }],
  });
  const view = render(<MemoryRouter><GlobalHotkeys /></MemoryRouter>);
  try {
    for (const [code, mode] of [['KeyC', 'command'], ['KeyF', 'search'], ['KeyP', 'project-session']]) {
      await act(async () => { fireEvent.keyDown(window, { code, altKey: true }); await vi.dynamicImportSettled(); });
      expect(useUiStore.getState()).toMatchObject({ paletteOpen: true, paletteMode: mode });
      act(() => useUiStore.getState().closePalette());
    }
  } finally { view.unmount(); }
});

it('reopens the last archived session without opening the palette', async () => {
  queryClient.setQueryData(KEYBINDINGS_QUERY_KEY, {
    'site.reopen-closed-session': [{ code: 'KeyT', alt: true, shift: true }],
  });
  const archive = vi.spyOn(api, 'archiveSession').mockResolvedValue({ ok: true });
  useApiStore.getState().pushClosedSession({ id: 'sess-archived', platform: 'opencode', timeUpdated: 123 });
  function CurrentLocation() { return <output>{useLocation().pathname}</output>; }
  try {
    render(<MemoryRouter><GlobalHotkeys /><CurrentLocation /></MemoryRouter>);
    fireEvent.keyDown(window, { code: 'KeyT', altKey: true, shiftKey: true });
    expect(await screen.findByText('/session/sess-archived')).toBeInTheDocument();
    expect(archive).toHaveBeenCalledExactlyOnceWith('opencode', 'sess-archived', 123, false);
    expect(useUiStore.getState().paletteOpen).toBe(false);
  } finally { archive.mockRestore(); }
});
