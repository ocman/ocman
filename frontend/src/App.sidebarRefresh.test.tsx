// @vitest-environment jsdom
import { act, renderHook } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import './App'; // Registers the app-wide session list refresh under test.
import { api, type Session } from './lib/api';
import { queryClient } from './lib/queryClient';
import { SIDEBAR_SESSIONS_KEY, getSidebarSessions, patchSessionLists, setSidebarStale } from './lib/sessionsCache';
import { __resetForTests, useGlobalEvents } from './lib/useGlobalEvents';
import { useSidebarSessions } from './pages/session-detail/useSidebarSessions';

let emit: (event: string, data: unknown) => void;
class FakeEventSource {
  listeners = new Map<string, (event: { data: string }) => void>();
  constructor() { emit = (event, data) => this.listeners.get(event)?.({ data: JSON.stringify(data) }); }
  addEventListener(name: string, listener: (event: { data: string }) => void) { this.listeners.set(name, listener); }
  close() {}
}

const row = { id: 'listed', platform: 'opencode', directory: '/repo', title: 'old', status: 'waiting', archived: false,
  seen: true, seenTimeUpdated: 1, timeUpdated: Date.now() } as Session;
let served: Session[];
let sessions: ReturnType<typeof vi.spyOn>;

// Stable across renders, like the page's own ref: a new one drops scheduled refreshes.
const options = { id: undefined, sessionId: undefined, abortSignalRef: { current: null }, navigate: vi.fn() };
const mountSidebar = () => renderHook(() => {
  useGlobalEvents();
  return useSidebarSessions(options);
});
const settle = () => act(() => vi.advanceTimersByTimeAsync(1000));
const change = (data: object) => act(() => emit('ocman.session.changed', { platform: row.platform, sessionID: row.id, ...data }));
const listed = (id = row.id) => getSidebarSessions().find((s) => s.id === id);

beforeEach(() => {
  vi.useFakeTimers();
  vi.stubGlobal('EventSource', FakeEventSource);
  served = [row];
  sessions = vi.spyOn(api, 'sessions').mockImplementation(async () => served);
  vi.spyOn(api, 'session').mockImplementation(async () => ({ session: listed() ?? row, messages: [], parts: [] }) as never);
  queryClient.setQueryData(SIDEBAR_SESSIONS_KEY, [row]);
});
afterEach(() => {
  __resetForTests();
  queryClient.clear();
  setSidebarStale(false);
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  vi.useRealTimers();
});

it.each([
  ['a running status', { status: 'busy' }],
  ['a finished status', { status: 'done' }],
  ['a title', { title: 'renamed' }],
  ['an archive', { archived: true, snoozedUntil: 0 }],
  ['a prompt time', { lastUserPromptAt: 5 }],
])('applies %s to a listed session without reading the sidebar list', async (_name, patch) => {
  mountSidebar();
  await settle();
  sessions.mockClear();
  await change({ patch });
  expect(listed()).toMatchObject(patch);
  await settle();
  expect(sessions).not.toHaveBeenCalled();
  expect(listed()).toMatchObject(patch);
});

it.each([
  ['a status event', { sessionID: 'new', patch: { status: 'busy' } }],
  ['a created session', { sessionID: 'new', session: { ...row, id: 'new' } }],
])('reads the sidebar list once for %s of an unknown session', async (_name, event) => {
  mountSidebar();
  await settle();
  sessions.mockClear();
  served = [row, { ...row, id: 'new' }];
  await change(event);
  await settle();
  expect(sessions).toHaveBeenCalledOnce();
  expect(listed('new')).toBeDefined();
});

it('reads the sidebar list for an event that carries no change', async () => {
  mountSidebar();
  await settle();
  sessions.mockClear();
  served = [{ ...row, pendingQuestion: true }];
  await change({ patch: null });
  await settle();
  expect(sessions).toHaveBeenCalledOnce();
  expect(listed()?.pendingQuestion).toBe(true);
});

it('updates pending flags from the row event and ignores Inbox changes', async () => {
  mountSidebar();
  await settle();
  sessions.mockClear();
  for (const pending of [true, false]) {
    const next = { ...row, pendingPermission: pending, pendingQuestion: pending };
    await act(() => emit('ocman.inbox.changed', {}));
    await change({ session: next, patch: next });
    expect(listed()).toMatchObject({ pendingPermission: pending, pendingQuestion: pending });
  }
  await settle();
  expect(sessions).not.toHaveBeenCalled();
});

it('reads the list when a newer partial event overtook a pending row', async () => {
  mountSidebar();
  await settle();
  sessions.mockClear();
  const next = { ...row, pendingPermission: true };
  served = [next];
  await change({ revision: 2, patch: { title: 'renamed' } });
  await change({ revision: 1, session: next, patch: next });
  expect(listed()?.title).toBe('renamed');
  await settle();
  expect(sessions).toHaveBeenCalledOnce();
  expect(listed()?.pendingPermission).toBe(true);
});

it('reads the list when a newer partial event overtook a failed row read', async () => {
  mountSidebar();
  await settle();
  sessions.mockClear();
  served = [{ ...row, pendingPermission: true }];
  await change({ revision: 4, patch: { title: 'renamed' } });
  await change({ revision: 3 });
  await settle();
  expect(sessions).toHaveBeenCalledOnce();
  expect(listed()?.pendingPermission).toBe(true);
});

it('keeps a queued read when the drawer closes and reopens during an older read', async () => {
  const view = renderHook(({ enabled }) => {
    useGlobalEvents();
    return useSidebarSessions({ ...options, enabled });
  }, { initialProps: { enabled: true } });
  await settle();
  sessions.mockClear();
  let finish!: (rows: Session[]) => void;
  sessions.mockImplementationOnce(() => new Promise<Session[]>((resolve) => { finish = resolve; }));
  await act(async () => { void view.result.current.loadRecentSessions(); });
  await change({ patch: null }); // Needs a read that starts after this event.
  view.rerender({ enabled: false });
  await settle();
  view.rerender({ enabled: true });
  await settle();
  expect(sessions).toHaveBeenCalledOnce();
  served = [{ ...row, pendingQuestion: true }];
  await act(async () => finish([row]));
  await settle();
  expect(sessions).toHaveBeenCalledTimes(2);
  expect(listed()?.pendingQuestion).toBe(true);
});

it('catches up on events missed while the sidebar was not shown', async () => {
  const events = renderHook(() => useGlobalEvents()); // The app shell keeps listening.
  const first = mountSidebar();
  await settle();
  first.unmount();
  sessions.mockClear();
  const again = mountSidebar();
  await settle();
  expect(sessions).not.toHaveBeenCalled(); // Nothing was missed.
  again.unmount();
  served = [{ ...row, status: 'busy' }];
  await change({ patch: { status: 'busy' } });
  patchSessionLists(row.id, { title: 'patched by another page' }, row.platform);
  sessions.mockRejectedValueOnce(new Error('offline'));
  const failing = mountSidebar();
  await settle();
  failing.unmount();
  expect(listed()?.status).toBe('waiting');
  sessions.mockClear();
  mountSidebar(); // The failed read did not settle the missed event.
  await settle();
  expect(sessions).toHaveBeenCalledOnce();
  expect(listed()?.status).toBe('busy');
  events.unmount();
});
