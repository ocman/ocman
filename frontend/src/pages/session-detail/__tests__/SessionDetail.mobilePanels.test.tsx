// @vitest-environment jsdom
//
// Phone overlay panels (#mobile layout): the sessions drawer and the
// details overlay are toggled from controls portalled into the header.
// The controls only *display* on <=768px via
// CSS, but their behaviour (state, Escape, auto-close on selection,
// seeding a pane into a collapsed right panel) is viewport-independent
// and testable in jsdom.

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, fireEvent, renderHook, screen, waitFor, within } from '@testing-library/react';
import { useShortcutDispatcher } from '../../../lib/shortcutRegistry';
import userEvent from '@testing-library/user-event';
import { flushPromises, makeSession, makeSessionDetail, renderSessionPage } from './harness';
import { useUiStore } from '../../../lib/uiStore';
import type { SessionInfo, FileChange } from '../../../lib/api';
import * as gitInfoHook from '../../../lib/useGitInfo';
import { visibleSidebarSessions } from '../../../lib/sidebarHelpers';
import { checkoutKey } from '../../../lib/projectIdentity';

let slot: HTMLDivElement;
let navigationSlot: HTMLSpanElement;
let titleSlot: HTMLSpanElement;

beforeEach(() => {
  Element.prototype.scrollIntoView = vi.fn() as unknown as typeof Element.prototype.scrollIntoView;
  (Element.prototype as unknown as { scrollTo: () => void }).scrollTo = vi.fn();
  // The toggles portal into the header slot normally rendered by
  // <Header> in App.tsx; the harness renders SessionDetail alone.
  slot = document.createElement('div');
  slot.id = 'header-actions-slot';
  navigationSlot = document.createElement('span');
  navigationSlot.id = 'header-navigation-slot';
  titleSlot = document.createElement('span');
  titleSlot.id = 'header-mobile-title-slot';
  document.body.appendChild(slot);
  document.body.appendChild(navigationSlot);
  document.body.appendChild(titleSlot);
});

afterEach(() => {
  slot.remove();
  navigationSlot.remove();
  titleSlot.remove();
  vi.restoreAllMocks();
});

describe('SessionDetail — phone overlay panels', () => {
  it('uses the sidebar order for Option+J/K', async () => {
    const previous = makeSession({ id: 'previous', title: 'Previous pinned', pinned: true, pinnedAt: 20, timeUpdated: 100 });
    const current = makeSession({ id: 'sess_1', title: 'Current pinned', pinned: true, pinnedAt: 10, timeUpdated: 200 });
    const next = makeSession({ id: 'next', title: 'Next unpinned', timeUpdated: 300 });
    const page = renderSessionPage({ sessionId: current.id, detail: makeSessionDetail(current), sessions: [next, current, previous] });
    const dispatcher = renderHook(() => useShortcutDispatcher());
    try {
      const input = await screen.findByRole('textbox');
      await waitFor(() => expect(visibleSidebarSessions.current?.map(row => row.id)).toEqual([previous.id, current.id, next.id]));
      input.blur();
      fireEvent.keyDown(window, { code: 'KeyJ', altKey: true });
      await waitFor(() => expect(vi.mocked(page.api.session).mock.calls.some(([id]) => id === next.id)).toBe(true));
      await act(async () => { page.navigate(`/session/${current.id}`); await flushPromises(); });
      fireEvent.keyDown(window, { code: 'KeyK', altKey: true });
      await waitFor(() => expect(vi.mocked(page.api.session).mock.calls.some(([id]) => id === previous.id)).toBe(true));
    } finally { dispatcher.unmount(); page.result.unmount(); }
  });

  it('dismisses the phone drawer when its active session is selected', async () => {
    vi.stubGlobal('matchMedia', () => ({ matches: true, addEventListener() {}, removeEventListener() {} }));
    const current = makeSession({ id: 'phone-active-review', title: 'Active conversation' });
    const page = renderSessionPage({ sessionId: current.id, detail: makeSessionDetail(current), sessions: [current] });
    try {
      const input = await screen.findByRole('textbox');
      fireEvent.input(input, { target: { value: 'Keep my draft' } });
      fireEvent.click(screen.getByTestId('mobile-details-toggle'));
      fireEvent.click(await screen.findByTestId('mobile-sessions-toggle'));
      expect(screen.getByTestId('session-layout').className).toContain('mobile-sidebar-open');
      fireEvent.click(await within(await screen.findByTestId('session-sidebar')).findByRole('button', { name: /Active conversation/ }));
      await waitFor(() => expect(screen.getByTestId('session-layout').className).not.toContain('mobile-sidebar-open'));
      expect(screen.getByRole('textbox')).toHaveValue('Keep my draft');
    } finally { page.result.unmount(); vi.unstubAllGlobals(); }
  });

  it('reveals the conversation when a notification targets the session already open', async () => {
    vi.stubGlobal('innerWidth', 390);
    const page = renderSessionPage({ sessionId: 'sess_1' });
    try {
      await screen.findByRole('textbox');
      fireEvent.click(screen.getByTestId('mobile-details-toggle'));
      expect(screen.getByTestId('session-layout').className).toContain('mobile-details-open');
      await act(async () => { page.navigate('/session/sess_1?notification=1&platform=opencode'); await flushPromises(); });
      expect(screen.getByTestId('session-layout').className).not.toContain('mobile-details-open');
    } finally { page.result.unmount(); vi.unstubAllGlobals(); }
  });
  it.each(['j', 'k'])('does not navigate after leaving during a pending Alt+%s read', async (key) => {
    vi.stubGlobal('innerWidth', 390);
    const current = makeSession({ id: 'sess_1' });
    const rows = [makeSession({ id: 'previous' }), current, makeSession({ id: 'next' })];
    const getSessions = vi.fn((_params, signal: AbortSignal) => new Promise((_resolve, reject) => {
      signal.addEventListener('abort', () => reject(new DOMException('aborted', 'AbortError')), { once: true });
    }));
    const page = renderSessionPage({ sessionId: current.id, storeOverrides: { getSessions, recentSessions: rows } });
    const dispatcher = renderHook(() => useShortcutDispatcher());
    try {
      const input = await screen.findByRole('textbox');
      input.blur();
      fireEvent.keyDown(window, { key, code: `Key${key.toUpperCase()}`, altKey: true });
      expect(getSessions).toHaveBeenCalledTimes(1);
      await act(async () => { page.navigate('/outside'); await flushPromises(); });
      expect(screen.queryByTestId('session-layout')).not.toBeInTheDocument();
      expect(vi.mocked(page.api.session).mock.calls.some(([id]) => id === 'previous' || id === 'next')).toBe(false);
    } finally { dispatcher.unmount(); page.result.unmount(); vi.unstubAllGlobals(); }
  });
  it('keeps branch-only search and archive candidates when the mobile drawer closes', async () => {
    vi.stubGlobal('innerWidth', 390);
    vi.stubGlobal('matchMedia', () => ({ matches: true, addEventListener() {}, removeEventListener() {} }));
    vi.spyOn(gitInfoHook, 'useCheckoutGitInfos').mockImplementation((checkouts) =>
      checkouts.some(({ directory }) => directory === '/branch') ? { [checkoutKey('/branch', 'local')]: { branch: 'feature-only' } as never } : {});
    const current = makeSession({ id: 'sess_1', directory: '/current', title: 'Current', timeCreated: 300, timeUpdated: 300 });
    const next = makeSession({ id: 'branch-session', directory: '/branch', title: 'Matching branch', timeCreated: 200, timeUpdated: 200 });
    const other = makeSession({ id: 'other-session', directory: '/other', title: 'Other', timeCreated: 100, timeUpdated: 100 });
    try {
      const { api } = renderSessionPage({ sessionId: current.id, detail: makeSessionDetail(current), sessions: [current, next, other] });
      await screen.findByRole('textbox');
      fireEvent.click(screen.getByRole('button', { name: 'Open session details' }));
      fireEvent.click(await screen.findByRole('button', { name: 'Open session list' }));
      await screen.findByText('Matching branch');
      fireEvent.change(screen.getByRole('searchbox', { name: 'Search sessions' }), { target: { value: 'feature-only' } });
      await waitFor(() => expect(visibleSidebarSessions.current?.map(row => row.id)).toEqual([current.id, next.id]));
      fireEvent.keyDown(window, { key: 'Escape' });
      expect(visibleSidebarSessions.current?.map(row => row.id)).toEqual([current.id, next.id]);
      const input = screen.getByRole('textbox');
      await userEvent.type(input, '/archive');
      fireEvent.click(screen.getByRole('button', { name: 'Send message' }));
      await waitFor(() => expect(vi.mocked(api.session).mock.calls.some(([id]) => id === next.id)).toBe(true));
    } finally { vi.unstubAllGlobals(); }
  });
  it('keeps branch labels for every machine when the active session changes owner', async () => {
    vi.spyOn(gitInfoHook, 'useCheckoutGitInfos').mockImplementation((checkouts) => Object.fromEntries(
      checkouts.map(({ directory, remoteId }) => [checkoutKey(directory, remoteId || 'local'), { branch: `${remoteId || 'local'}-branch` } as never]),
    ));
    const local = makeSession({ id: 'sess_1', directory: '/repo', title: 'Local session', remoteId: 'local' });
    const remote = makeSession({ id: 'remote-session', directory: '/repo', title: 'Remote session', remoteId: 'box', platform: 'r-box:opencode' });
    const page = renderSessionPage({ sessionId: local.id, detail: makeSessionDetail(local), sessions: [local, remote] });
    await screen.findByRole('textbox');
    await waitFor(() => expect(screen.getByTitle('Current branch: local-branch')).toBeInTheDocument());
    expect(screen.getByTitle('Current branch: box-branch')).toBeInTheDocument();
    await act(async () => { page.navigate(`/session/${remote.id}`); await flushPromises(); });
    await waitFor(() => expect(screen.getByTitle('Current branch: box-branch')).toBeInTheDocument());
    expect(screen.getByTitle('Current branch: local-branch')).toBeInTheDocument();
  });
  it.each(['archive', 'next'] as const)('reports a forced current-session fallback failure for %s', async (action) => {
    vi.stubGlobal('innerWidth', 390);
    try {
      const { store } = renderSessionPage({ sessionId: 'sess_1', sessions: [], storeOverrides: {
        getSession: vi.fn().mockImplementation((_id: string, limit?: number) => limit === 1
          ? Promise.reject(new Error('Fallback unavailable'))
          : Promise.resolve(makeSessionDetail(makeSession({ id: 'sess_1' })))),
      } });
      const input = await screen.findByRole('textbox');
      if (action === 'archive') {
        await userEvent.type(input, '/archive');
        fireEvent.click(screen.getByRole('button', { name: 'Send message' }));
      } else {
        const dispatcher = renderHook(() => useShortcutDispatcher());
        input.blur(); fireEvent.keyDown(window, { key: 'j', code: 'KeyJ', altKey: true }); dispatcher.unmount();
      }
      expect(await screen.findByText('Could not load session navigation: Fallback unavailable')).toBeInTheDocument();
      expect(store.archiveSession).not.toHaveBeenCalled();
    } finally { vi.unstubAllGlobals(); }
  });
  it.each(['archive', 'next'] as const)('reports a failed cold navigation read for %s without redirecting', async (action) => {
    vi.stubGlobal('innerWidth', 390);
    try {
      const { store } = renderSessionPage({ sessionId: 'sess_1', storeOverrides: { getSessions: vi.fn().mockRejectedValue(new Error('offline')) } });
      const input = await screen.findByRole('textbox');
      if (action === 'archive') {
        await userEvent.type(input, '/archive');
        fireEvent.click(screen.getByRole('button', { name: 'Send message' }));
      } else {
        const dispatcher = renderHook(() => useShortcutDispatcher());
        input.blur();
        fireEvent.keyDown(window, { key: 'j', code: 'KeyJ', altKey: true });
        dispatcher.unmount();
      }
      expect(await screen.findByText('Could not load session navigation: offline')).toBeInTheDocument();
      expect(store.archiveSession).not.toHaveBeenCalled();
    } finally { vi.unstubAllGlobals(); }
  });
  it.each(['archive', 'next'] as const)('loads cold-mobile navigation candidates on demand for %s', async (action) => {
    vi.stubGlobal('innerWidth', 390);
    try {
      const current = makeSession({ id: 'sess_1', title: 'Current', timeCreated: 200, timeUpdated: 200 });
      const next = makeSession({ id: 'sess_next', title: 'Next', timeCreated: 100, timeUpdated: 100 });
      const { store, api } = renderSessionPage({ sessionId: current.id, detail: makeSessionDetail(current), sessions: [current, next] });
      const input = await screen.findByRole('textbox');
      expect(store.getSessions).not.toHaveBeenCalled();
      if (action === 'archive') {
        await userEvent.type(input, '/archive');
        fireEvent.click(screen.getByRole('button', { name: 'Send message' }));
      } else {
        const dispatcher = renderHook(() => useShortcutDispatcher());
        input.blur();
        fireEvent.keyDown(window, { key: 'j', code: 'KeyJ', altKey: true });
        dispatcher.unmount();
      }
      await waitFor(() => expect(vi.mocked(api.session).mock.calls.some(([id]) => id === next.id)).toBe(true));
      expect(store.getSessions).toHaveBeenCalledTimes(1);
      expect(screen.getByTestId('session-layout').className).not.toContain('mobile-sidebar-open');
    } finally { vi.unstubAllGlobals(); }
  });
  it('loads Move destinations independently of the closed mobile sidebar', async () => {
    vi.stubGlobal('innerWidth', 390);
    try {
      const projects = vi.fn().mockResolvedValue([{ directory: '/destination', remoteId: 'local', name: 'Destination', archived: false }]);
      renderSessionPage({ sessionId: 'sess_1', apiOverrides: { projects } });
      const input = await screen.findByRole('textbox');
      await userEvent.type(input, '/move');
      fireEvent.click(screen.getByRole('button', { name: 'Send message' }));
      await screen.findByPlaceholderText('Search directories');
      expect(await screen.findByText('/destination')).toBeInTheDocument();
      expect(projects).toHaveBeenCalledTimes(1);
      expect(screen.getByTestId('session-layout').className).not.toContain('mobile-sidebar-open');
    } finally { vi.unstubAllGlobals(); }
  });

  it('retains open desktop pane controls across document hide and resume', async () => {
    let hidden = false;
    const visibility = vi.spyOn(document, 'hidden', 'get').mockImplementation(() => hidden);
    useUiStore.setState({ changesSidebarOpenTabs: ['session'] });
    renderSessionPage({ sessionId: 'sess_1' });
    const fullscreen = await screen.findByRole('button', { name: 'Fullscreen' });
    act(() => { hidden = true; document.dispatchEvent(new Event('visibilitychange')); });
    expect(screen.getByRole('button', { name: 'Fullscreen' })).toBe(fullscreen);
    act(() => { hidden = false; document.dispatchEvent(new Event('visibilitychange')); });
    expect(screen.getByRole('button', { name: 'Fullscreen' })).toBe(fullscreen);
    visibility.mockRestore();
  });

  it('keeps the fullscreen diff and selected file across document hide/resume', async () => {
    let hidden = false;
    const visibility = vi.spyOn(document, 'hidden', 'get').mockImplementation(() => hidden);
    useUiStore.setState({ changesSidebarOpenTabs: ['session'] });
    const files: FileChange[] = ['first.ts', 'second.ts'].map((path) => ({ path, displayPath: path, additions: 1, deletions: 0, editCount: 1, firstEditAt: 0, lastEditAt: 0, before: '', after: 'hello\n', edits: [] }));
    const { result } = renderSessionPage({ sessionId: 'sess_1', sessionChanges: { sessionId: 'sess_1', supported: true, totalAdditions: 2, totalDeletions: 0, filesChanged: 2, files } });
    try {
      const fullscreen = await screen.findByRole('button', { name: 'Fullscreen' });
      await waitFor(() => expect(fullscreen).toBeEnabled());
      await userEvent.click(fullscreen);
      const dialog = screen.getByRole('dialog', { name: 'Session changes' });
      const tree = within((await within(dialog).findByTestId('changed-files-tree')).shadowRoot as unknown as HTMLElement);
      const second = tree.getByRole('treeitem', { name: 'second.ts' });
      await userEvent.click(second);
      expect(second).toHaveAttribute('aria-selected', 'true');
      act(() => { hidden = true; document.dispatchEvent(new Event('visibilitychange')); });
      expect(screen.getByRole('dialog', { name: 'Session changes' })).toBe(dialog);
      act(() => { hidden = false; document.dispatchEvent(new Event('visibilitychange')); });
      expect(screen.getByRole('dialog', { name: 'Session changes' })).toBe(dialog);
      expect(second).toHaveAttribute('aria-selected', 'true');
    } finally { result.unmount(); visibility.mockRestore(); }
  });
  it('loads the session list only after the mobile sidebar opens', async () => {
    vi.stubGlobal('innerWidth', 390);
    try {
      const { store } = renderSessionPage({ sessionId: 'sess_1' });
      await flushPromises();
      expect(store.getSessions).not.toHaveBeenCalled();
      fireEvent.click(screen.getByTestId('mobile-sessions-toggle'));
      await waitFor(() => expect(store.getSessions).toHaveBeenCalledTimes(1));
      fireEvent.keyDown(window, { key: 'Escape' });
      fireEvent.click(screen.getByTestId('mobile-sessions-toggle'));
      await waitFor(() => expect(store.getSessions).toHaveBeenCalledTimes(2));
    } finally {
      vi.unstubAllGlobals();
    }
  });
  it('toggles the sessions drawer and closes it on Escape', async () => {
    renderSessionPage({ sessionId: 'sess_1' });
    await flushPromises();

    const layout = screen.getByTestId('session-layout');
    const toggle = screen.getByTestId('mobile-sessions-toggle');
    expect(layout.className).not.toContain('mobile-sidebar-open');
    expect(toggle).toHaveAttribute('aria-expanded', 'false');
    expect(toggle).toHaveAccessibleName('Open session list');
    expect(within(navigationSlot).getByRole('link', { name: 'Back to sessions' })).toHaveAttribute('href', '/sessions');

    fireEvent.click(toggle);
    expect(screen.getByTestId('session-layout').className).toContain('mobile-sidebar-open');
    expect(screen.getByRole('button', { name: 'Close session list' })).toBeInTheDocument();
    expect(screen.queryByTestId('mobile-sessions-toggle')).not.toBeInTheDocument();
    expect(titleSlot).toHaveTextContent('Sessions');

    fireEvent.click(screen.getByRole('button', { name: 'Close session list' }));
    expect(screen.getByTestId('session-layout').className).not.toContain('mobile-sidebar-open');
    fireEvent.click(screen.getByTestId('mobile-sessions-toggle'));

    fireEvent.keyDown(window, { key: 'Escape' });
    expect(screen.getByTestId('session-layout').className).not.toContain('mobile-sidebar-open');
  });

  it('selecting the current session closes the drawer without a Back to chat button', async () => {
    renderSessionPage({ sessionId: 'sess_1' });
    await flushPromises();

    fireEvent.click(screen.getByTestId('mobile-sessions-toggle'));
    expect(screen.getByTestId('session-layout').className).toContain('mobile-sidebar-open');
    fireEvent.click(await within(await screen.findByTestId('session-sidebar')).findByRole('button', { name: /Test session/ }));
    expect(screen.getByTestId('session-layout').className).not.toContain('mobile-sidebar-open');
  });

  it('the two panels are mutually exclusive', async () => {
    renderSessionPage({ sessionId: 'sess_1' });
    await flushPromises();

    fireEvent.click(screen.getByTestId('mobile-details-toggle'));
    fireEvent.click(screen.getByTestId('mobile-sessions-toggle'));
    const layout = screen.getByTestId('session-layout');
    expect(layout.className).toContain('mobile-sidebar-open');
    expect(layout.className).not.toContain('mobile-details-open');
    expect(screen.queryByTestId('mobile-details-toggle')).not.toBeInTheDocument();
  });

  it('opening details with a collapsed right panel seeds the info pane', async () => {
    useUiStore.setState({ changesSidebarOpenTabs: [] });
    renderSessionPage({ sessionId: 'sess_1' });
    await flushPromises();

    fireEvent.click(screen.getByTestId('mobile-details-toggle'));
    expect(screen.getByTestId('session-layout').className).toContain('mobile-details-open');
    expect(useUiStore.getState().changesSidebarOpenTabs).toEqual(['info']);
  });

  it('opening details with panes already open keeps them', async () => {
    useUiStore.setState({ changesSidebarOpenTabs: ['session'] });
    renderSessionPage({ sessionId: 'sess_1' });
    await flushPromises();

    fireEvent.click(screen.getByTestId('mobile-details-toggle'));
    expect(useUiStore.getState().changesSidebarOpenTabs).toEqual(['session']);
  });

  it('closes details after jumping to a commit source', async () => {
    useUiStore.setState({ changesSidebarOpenTabs: ['info'] });
    const session = makeSession();
    const detail = makeSessionDetail(session, {
      messages: [{ id: 'message-1', sessionId: session.id, timeCreated: 1, data: { role: 'assistant' } }],
      parts: [{ id: 'part-1', messageId: 'message-1', sessionId: session.id, data: { type: 'tool', tool: 'bash', callID: 'call-1', state: { status: 'completed' } } }],
    });
    const sessionInfo: SessionInfo = {
      sessionId: session.id, supported: false,
      context: { tokens: 0, cost: 0, estCost: 0 },
      tokens: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0 },
      messages: { user: 0, assistant: 0 }, mcpServers: [], lspServers: [],
      commitCaptureSupported: true,
      commits: [{ order: 1, sha: 'abc1234', branch: 'main', subject: 'Close details', sourceMessageId: 'message-1', toolPartId: 'part-1', toolCallId: 'call-1', observedAt: 1 }],
    };
    renderSessionPage({ detail, sessionInfo });
    await screen.findByTestId('assistant-thread');
    fireEvent.click(screen.getByTestId('mobile-details-toggle'));
    expect(screen.getByTestId('session-layout')).toHaveClass('mobile-details-open');

    fireEvent.click(await screen.findByRole('button', { name: 'Open source call for commit abc1234 on main: Close details' }));

    expect(screen.getByTestId('session-layout')).not.toHaveClass('mobile-details-open');
  });

  it('closes an open overlay on an external route change (palette, redirect)', async () => {
    const other = makeSession({ id: 'sess_2', title: 'Other session' });
    const active = makeSession({ id: 'sess_1' });
    const handle = renderSessionPage({
      sessionId: 'sess_1',
      detail: makeSessionDetail(active),
      sessions: [active, other],
    });
    await flushPromises();

    fireEvent.click(screen.getByTestId('mobile-details-toggle'));
    expect(screen.getByTestId('session-layout').className).toContain('mobile-details-open');

    // Navigate WITHOUT going through the drawer — e.g. the command
    // palette or the closed-session-reopen shortcut.
    handle.navigate('/session/sess_2');

    await waitFor(() => {
      expect(screen.getByTestId('session-layout').className).not.toContain('mobile-details-open');
    });
  });

  it('selecting a session from the drawer closes it', async () => {
    const other = makeSession({ id: 'sess_2', title: 'Other session' });
    const active = makeSession({ id: 'sess_1' });
    renderSessionPage({
      sessionId: 'sess_1',
      detail: makeSessionDetail(active),
      sessions: [active, other],
    });
    await flushPromises();

    fireEvent.click(screen.getByTestId('mobile-sessions-toggle'));
    expect(screen.getByTestId('session-layout').className).toContain('mobile-sidebar-open');

    const row = await screen.findByText('Other session');
    fireEvent.click(row);

    await waitFor(() => {
      expect(screen.getByTestId('session-layout').className).not.toContain('mobile-sidebar-open');
    });
  });
});
