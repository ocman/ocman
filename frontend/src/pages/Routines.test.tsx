// @vitest-environment jsdom
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { notifyManager } from '@tanstack/react-query';
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter, useLocation, useNavigate } from 'react-router-dom';
import { api, type Routine } from '../lib/api';
import { Routines } from './Routines';
import { renderWithQuery as renderQuery } from '../test/renderWithQuery';
import { RoutineHistoryDrawer } from './RoutineHistoryDrawer';
import { StrictMode, type ReactElement } from 'react';
import { formatDateTimeShort } from '../lib/format';
import type { PlatformCapabilityEntry, RoutineRun, WebhookInbox } from '../lib/api.types';
import { useMachinePlatforms } from '../lib/useCapabilities';
import { ROUTINES_POLL_MS } from '../lib/routineQueries';
import { ConfirmProvider } from '../components/ConfirmDialog';
import { APIError } from '../lib/api.requests';

vi.mock('../lib/headerContext', () => ({ usePageTitle: vi.fn() }));
vi.mock('../lib/useCapabilities', () => ({ useMachinePlatforms: vi.fn(() => []) }));
vi.mock('../lib/api', () => ({ api: { projects: vi.fn(), sessions: vi.fn(), agents: vi.fn(), sessionModels: vi.fn(), prepareSession: vi.fn(), getWebhookRelay: vi.fn().mockResolvedValue({ relayUrl: 'https://relay', hasEnrollmentToken: true }), routines: { list: vi.fn(), get: vi.fn(), create: vi.fn(), update: vi.fn(), remove: vi.fn(), run: vi.fn(), history: vi.fn(), stats: vi.fn() }, webhookInboxes: { list: vi.fn(), deliveries: vi.fn(), subscribe: vi.fn(), unsubscribe: vi.fn(), redeliver: vi.fn() } } }));

const routine: Routine = {
  id: 'routine-1', name: 'Morning check', prompt: 'Inspect the build', directory: '/repo', remoteId: 'local',
  agent: 'plan', model: 'anthropic/claude-sonnet-4',
  sessionMode: 'new', sessionId: '',
  scheduleKind: 'cron', scheduleConfigJSON: '{"cron":"0 9 * * *","timezone":"Europe/Brussels"}', permissionRulesJSON: '[]', nextDueAt: 2_000_000,
  enabled: true, deleted: false, deleteAfterSuccess: false, archiveSessionAfterSuccess: true, notifyOnSuccess: true, createdAt: 1_000, updatedAt: 1_000,
};

const inbox: WebhookInbox = {
  id: 'inbox-1', name: 'forgejo', relayUrl: 'https://relay', ingestionUrl: '/i/inbox/token', keyVersion: 2, createdAt: 1_000, secretHeader: '', secret: '', counts: { terminal: 1, failure: 2 },
  subscriptions: [{ id: 'sub-1', inboxId: 'inbox-1', routineId: 'routine-1', headerPredicates: '{"x-forgejo-event":{"equals":"pull_request"}}', jsonPredicates: '{"/action":{"oneOf":["opened","synchronized"]}}', createdAt: 1 }],
};

function LocationProbe() {
  const location = useLocation();
  const navigate = useNavigate();
  return <><output data-testid="location">{location.pathname}{location.search}</output><button onClick={() => navigate(-1)}>Back</button><button onClick={() => navigate(1)}>Forward</button></>;
}

function withConfirm(ui: ReactElement) {
  return <ConfirmProvider>{ui}</ConfirmProvider>;
}

function renderWithQuery(ui: ReactElement) {
  return renderQuery(withConfirm(ui));
}

describe('Routines', () => {
  it('opens the project picker only for an unbound routine and refreshes after launch', async () => {
    vi.mocked(api.routines.list).mockResolvedValue([{ ...routine, directory: '', scheduleKind: 'none' }]);
    renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);
    const row = await screen.findByRole('row', { name: 'View Morning check history' });
    await userEvent.click(within(row).getByRole('button', { name: 'Run' }));
    expect(api.routines.run).not.toHaveBeenCalled();
    await userEvent.click(screen.getByRole('combobox', { name: 'Run project' }));
    await userEvent.click(await screen.findByRole('option', { name: '/repo' }));
    await userEvent.click(screen.getByRole('button', { name: 'Run now' }));
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Run routine' })).not.toBeInTheDocument());
    expect(api.routines.run).toHaveBeenCalledWith('routine-1', '/repo');
    expect(api.routines.list).toHaveBeenCalledTimes(2);
  });

  it('shows a dedicated failure with retry instead of a false empty routine list', async () => {
    vi.mocked(api.routines.list).mockRejectedValueOnce(new Error('Routines offline')).mockResolvedValue([routine]);
    renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);
    expect(await screen.findByRole('heading', { name: 'Routines are unavailable' })).toBeVisible();
    expect(screen.queryByText('No routines yet.')).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole('button', { name: 'Retry' }));
    expect(await screen.findByRole('row', { name: 'View Morning check history' })).toBeVisible();
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  });

  it('shows a dedicated failure rather than empty webhook inboxes', async () => {
    vi.mocked(api.webhookInboxes.list).mockRejectedValue(new Error('Inboxes offline'));
    renderWithQuery(<MemoryRouter initialEntries={['/routines?tab=inboxes']}><Routines /></MemoryRouter>);
    expect(await screen.findByRole('heading', { name: 'Webhook inboxes are unavailable' })).toBeVisible();
    expect(screen.queryByText('No webhook inboxes yet.')).not.toBeInTheDocument();
  });

  it('uses skeletons for initial routine loading', () => {
    vi.mocked(api.routines.list).mockReturnValue(new Promise(() => {}));
    renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);
    expect(screen.getByRole('table', { name: 'Loading routines' })).toHaveAttribute('aria-busy', 'true');
  });

  it('shows routines without waiting for an independent inbox request', async () => {
    vi.mocked(api.webhookInboxes.list).mockReturnValue(new Promise(() => {}));
    renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);
    expect(await screen.findByRole('row', { name: 'View Morning check history' })).toBeVisible();
  });

  it.each([true, false])('keeps the successful routine view on refresh failure, empty=%s', async (empty) => {
    vi.mocked(api.routines.list).mockResolvedValue(empty ? [] : [routine]);
    const { client } = renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);
    if (empty) await screen.findByRole('heading', { name: 'No routines yet' });
    else await screen.findByRole('row', { name: 'View Morning check history' });
    vi.mocked(api.routines.list).mockRejectedValue(new Error('Refresh offline'));
    await act(async () => { await client.invalidateQueries({ queryKey: ['routines'] }); });
    expect(await screen.findByRole('alert')).toHaveTextContent('Refresh offline');
    expect(screen.queryByRole('heading', { name: 'Routines are unavailable' })).not.toBeInTheDocument();
    if (empty) expect(screen.getByRole('heading', { name: 'No routines yet' })).toBeVisible();
    else expect(screen.getByRole('row', { name: 'View Morning check history' })).toBeVisible();
  });

  it('clears a failed Retry alert when polling recovers', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
    const { client } = renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);
    await screen.findByRole('row', { name: 'View Morning check history' });
    vi.mocked(api.routines.list).mockRejectedValue(new Error('Routine list offline'));
    await act(async () => { await vi.advanceTimersByTimeAsync(ROUTINES_POLL_MS); });
    expect(await screen.findByRole('alert')).toHaveTextContent('Routine list offline');
    await userEvent.click(screen.getByRole('button', { name: 'Retry' }));
    await waitFor(() => expect(api.routines.list).toHaveBeenCalledTimes(3));
    await waitFor(() => expect(screen.getByRole('button', { name: 'Retry' })).toBeEnabled());
    vi.mocked(api.routines.list).mockResolvedValue([routine]);
    await act(async () => { await vi.advanceTimersByTimeAsync(ROUTINES_POLL_MS); });
    await waitFor(() => expect(client.getQueryState(['routines'])?.status).toBe('success'));
    expect(screen.getByRole('row', { name: 'View Morning check history' })).toBeVisible();
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  });

  it.each(['routine-1', 'routine-2'])('keeps the new %s drawer and draft when an earlier save finishes after navigation', async (nextID) => {
    // Only the save refresh is under test; slow runners must not add polling reads.
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
    const other = { ...routine, id: 'routine-2', name: 'Evening check' };
    vi.mocked(api.routines.list).mockResolvedValue([routine, other]);
    let finish!: (value: Routine) => void;
    vi.mocked(api.routines.update).mockReturnValueOnce(new Promise((resolve) => { finish = resolve; }));
    const user = userEvent.setup();
    renderWithQuery(<MemoryRouter><LocationProbe /><Routines /></MemoryRouter>);
    await user.click(within(await screen.findByRole('row', { name: `View ${routine.name} history` })).getByRole('button', { name: 'Settings' }));
    await user.click(screen.getByRole('button', { name: 'Save changes' }));
    await waitFor(() => expect(api.routines.update).toHaveBeenCalledOnce());
    // Browser Back bypasses the drawer's disabled close button.
    fireEvent.click(screen.getByRole('button', { name: 'Back' }));
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    const next = nextID === routine.id ? routine : other;
    await user.click(within(screen.getByRole('row', { name: `View ${next.name} history` })).getByRole('button', { name: 'Settings' }));
    await user.clear(screen.getByLabelText('Name'));
    await user.type(screen.getByLabelText('Name'), 'Unsaved second draft');
    vi.mocked(api.webhookInboxes.list).mockRejectedValueOnce(new Error('Background refresh unavailable'));
    await act(async () => finish(routine));
    await waitFor(() => expect(api.routines.list).toHaveBeenCalledTimes(2));
    expect(screen.getByRole('dialog', { name: next.name })).toBeInTheDocument();
    expect(screen.getByLabelText('Name')).toHaveValue('Unsaved second draft');
    expect(screen.getByTestId('location')).toHaveTextContent(`routine=${nextID}&view=settings`);
    expect(screen.getByRole('alert')).toHaveTextContent('Background refresh unavailable');
  });
  it.each(['pending', 'failed'] as const)('opens New routine while the inbox list is %s', async (state) => {
    vi.mocked(api.webhookInboxes.list).mockImplementation(() => state === 'pending'
      ? new Promise(() => {}) : Promise.reject(new Error('Inboxes unavailable')));
    const user = userEvent.setup();
    renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);
    await user.click(await screen.findByRole('button', { name: 'New routine' }));
    const dialog = await screen.findByRole('dialog', { name: 'New routine' });
    expect(within(dialog).getByLabelText('Name')).toBeInTheDocument();
    await user.click(within(dialog).getByRole('button', { name: 'Cancel' }));
    expect(screen.queryByRole('dialog', { name: 'New routine' })).not.toBeInTheDocument();
    if (state === 'failed') expect(await screen.findByRole('alert')).toHaveTextContent('Inboxes unavailable');
  });

  it('keeps a subscription when a direct settings link loads before its inboxes', async () => {
    let releaseInboxes!: (inboxes: WebhookInbox[]) => void;
    vi.mocked(api.webhookInboxes.list).mockReturnValueOnce(new Promise((resolve) => { releaseInboxes = resolve; }));
    vi.mocked(api.routines.update).mockResolvedValue(routine);
    const user = userEvent.setup();
    renderWithQuery(<MemoryRouter initialEntries={['/routines?routine=routine-1&view=settings']}><Routines /></MemoryRouter>);
    await waitFor(() => expect(api.routines.list).toHaveBeenCalled());
    // The routine is known but its trigger is not: no editor yet.
    expect(screen.queryByLabelText('Name')).not.toBeInTheDocument();
    await act(async () => releaseInboxes([inbox]));
    await user.clear(await screen.findByLabelText('Name'));
    await user.type(screen.getByLabelText('Name'), 'Renamed check');
    await user.click(screen.getByRole('button', { name: 'Save changes' }));
    await waitFor(() => expect(api.routines.update).toHaveBeenCalledWith(routine.id, expect.objectContaining({ name: 'Renamed check' })));
    expect(api.webhookInboxes.unsubscribe).not.toHaveBeenCalled();
    expect(api.webhookInboxes.subscribe).toHaveBeenCalledWith('inbox-1', expect.objectContaining({ routineId: 'routine-1' }));
  });

  it('opens direct routine links and tracks tabs, close and browser back in the URL', async () => {
    const user = userEvent.setup();
    renderWithQuery(<MemoryRouter initialEntries={['/routines?routine=routine-1&view=settings']}><LocationProbe /><Routines /></MemoryRouter>);
    await screen.findByRole('dialog', { name: routine.name });
    expect(screen.getByRole('tab', { name: 'Settings' })).toHaveAttribute('aria-selected', 'true');
    await user.click(screen.getByRole('tab', { name: 'Stats' }));
    expect(screen.getByTestId('location')).toHaveTextContent('/routines?routine=routine-1&view=stats');
    expect(await screen.findByRole('row', { name: 'Total runs 60' })).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Close routine history' }));
    expect(screen.getByTestId('location')).toHaveTextContent(/^\/routines$/);
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Back' }));
    expect(await screen.findByRole('dialog', { name: routine.name })).toBeInTheDocument();
    expect(screen.getByRole('tab', { name: 'Stats' })).toHaveAttribute('aria-selected', 'true');
  });

  it('reports an unavailable routine link', async () => {
    vi.mocked(api.routines.get).mockRejectedValueOnce(new APIError('not found', 404));
    renderWithQuery(<MemoryRouter initialEntries={['/routines?routine=missing']}><Routines /></MemoryRouter>);
    expect(await screen.findByRole('alert')).toHaveTextContent('This routine is unavailable.');
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  });
  it('opens retained history for a deleted routine without exposing settings', async () => {
    vi.mocked(api.routines.list).mockResolvedValue([]);
    vi.mocked(api.routines.get).mockResolvedValueOnce({ ...routine, deleted: true });
    renderWithQuery(<MemoryRouter initialEntries={['/routines?routine=routine-1&view=settings']}><Routines /></MemoryRouter>);
    const drawer = await screen.findByRole('dialog', { name: routine.name });
    expect(await within(drawer).findByText('agent stopped')).toBeVisible();
    expect(within(drawer).queryByRole('tab', { name: 'Settings' })).not.toBeInTheDocument();
  });
  it('retries the detail lookup when retained history cannot load', async () => {
    const user = userEvent.setup();
    vi.mocked(api.routines.list).mockResolvedValue([]);
    vi.mocked(api.routines.get).mockRejectedValueOnce(new Error('Connection lost')).mockResolvedValueOnce({ ...routine, deleted: true });
    renderWithQuery(<MemoryRouter initialEntries={['/routines?routine=routine-1']}><Routines /></MemoryRouter>);
    expect(await screen.findByRole('alert')).toHaveTextContent('Connection lost');
    await user.click(screen.getByRole('button', { name: 'Retry' }));
    expect(await screen.findByRole('dialog', { name: routine.name })).toBeVisible();
  });
  it('keeps settings edits when switching between drawer tabs', async () => {
    const user = userEvent.setup();
    renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);
    await user.click(await screen.findByRole('row', { name: 'View Morning check history' }));
    await user.click(screen.getByRole('tab', { name: 'Settings' }));
    await user.clear(screen.getByLabelText('Name'));
    await user.type(screen.getByLabelText('Name'), 'Changed routine');
    await user.click(screen.getByRole('tab', { name: 'History' }));
    expect(screen.queryByRole('textbox', { name: 'Name' })).not.toBeInTheDocument();
    await user.click(screen.getByRole('tab', { name: 'Settings' }));
    expect(screen.getByLabelText('Name')).toHaveValue('Changed routine');
    await user.click(screen.getByRole('button', { name: 'Save changes' }));
    await waitFor(() => expect(api.routines.update).toHaveBeenCalledWith(routine.id, expect.objectContaining({ name: 'Changed routine' })));
  });
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(api.routines.stats).mockResolvedValue({ totalRuns: 60, states: { success: 60 }, averageDurationMs: 1000, totalCost: 1, totalEstCost: 2, costSessions: 1, missingSessions: 0 });
    vi.mocked(api.projects).mockResolvedValue([{ directory: '/repo', archived: false } as never]);
    vi.mocked(api.sessions).mockResolvedValue([{ id: 'catalog', title: 'Catalog source', directory: '/repo', remoteId: 'local', archived: false } as never]);
    vi.mocked(api.agents).mockResolvedValue([{ name: 'build' }, { name: 'plan' }]);
    vi.mocked(api.sessionModels).mockResolvedValue({ hasProviders: true, models: [{ provider: 'openai', model: 'gpt-5.4' }, { provider: 'anthropic', model: 'claude-sonnet-4' }] });
    vi.mocked(api.prepareSession).mockResolvedValue({ platform: 'opencode', agents: [{ name: 'build' }, { name: 'plan' }], commands: [],
      models: { hasProviders: true, models: [{ provider: 'openai', model: 'gpt-5.4' }, { provider: 'anthropic', model: 'claude-sonnet-4' }] } } as never);
    vi.mocked(api.routines.list).mockResolvedValue([routine]);
    vi.mocked(api.routines.history).mockResolvedValue([{ id: 'run-1', routineId: routine.id, routineUpdatedAt: routine.updatedAt, routineName: routine.name, prompt: routine.prompt, directory: '/repo', remoteId: 'local', agent: routine.agent, model: routine.model, sessionMode: 'new', targetSessionId: '', trigger: 'manual', platform: 'opencode', sessionId: 'session-1', state: 'failure', error: 'agent stopped', occurrenceAt: 1_000, createdAt: 1_000 }]);
    vi.mocked(api.routines.create).mockResolvedValue(routine);
    vi.mocked(api.routines.update).mockResolvedValue(routine);
    vi.mocked(api.routines.remove).mockResolvedValue(undefined);
    vi.mocked(api.routines.run).mockResolvedValue({} as never);
    vi.mocked(api.webhookInboxes.list).mockResolvedValue([]);
    vi.mocked(api.webhookInboxes.deliveries).mockResolvedValue([]);
    vi.mocked(api.webhookInboxes.subscribe).mockResolvedValue({} as never);
    vi.mocked(api.webhookInboxes.unsubscribe).mockResolvedValue(undefined);
  });

  afterEach(() => vi.useRealTimers());
  // Deliver react-query notifications synchronously: the default scheduler
  // defers them to a timer that the fake-timer polling tests never flush.
  beforeAll(() => notifyManager.setScheduler((callback) => callback()));
  afterAll(() => notifyManager.setScheduler((callback) => setTimeout(callback, 0)));

  it('replays the initial history request after StrictMode aborts the first', async () => {
    vi.mocked(api.routines.history).mockReturnValueOnce(new Promise(() => {}));
    render(<StrictMode>{withConfirm(<MemoryRouter><RoutineHistoryDrawer routine={routine} refreshKey={0} onClose={vi.fn()} /></MemoryRouter>)}</StrictMode>);
    expect(await screen.findByText('manual')).toBeInTheDocument();
    expect(api.routines.history).toHaveBeenCalledTimes(2);
    expect(vi.mocked(api.routines.history).mock.calls[0][2]?.aborted).toBe(true);
  });

  it('resumes history independently when the inbox-list refresh fails', async () => {
    let hidden = false;
    const visibility = vi.spyOn(document, 'hidden', 'get').mockImplementation(() => hidden);
    // react-query's focus manager reads visibilityState.
    vi.spyOn(document, 'visibilityState', 'get').mockImplementation(() => hidden ? 'hidden' : 'visible');
    vi.mocked(api.routines.history).mockReturnValueOnce(new Promise(() => {}));
    const view = renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);
    try {
      fireEvent.click(await screen.findByText('Morning check'));
      await waitFor(() => expect(api.routines.history).toHaveBeenCalledTimes(1));
      act(() => { hidden = true; document.dispatchEvent(new Event('visibilitychange', { bubbles: true })); });
      vi.mocked(api.webhookInboxes.list).mockRejectedValueOnce(new Error('Inbox unavailable'));
      act(() => { hidden = false; document.dispatchEvent(new Event('visibilitychange', { bubbles: true })); });
      await waitFor(() => expect(api.routines.history).toHaveBeenCalledTimes(2));
      expect(await screen.findByText('manual')).toBeInTheDocument();
    } finally { view.unmount(); visibility.mockRestore(); }
  });

  it('cancels a pending history refresh before it reads older running pages', async () => {
    let hidden = false;
    const visibility = vi.spyOn(document, 'hidden', 'get').mockImplementation(() => hidden);
    // react-query's focus manager reads visibilityState.
    vi.spyOn(document, 'visibilityState', 'get').mockImplementation(() => hidden ? 'hidden' : 'visible');
    const all = Array.from({ length: 60 }, (_, i) => mkRun(`run-${60 - i}`, 100_000 - i * 1000, i === 55 ? { state: 'running' } : {}));
    vi.mocked(api.routines.history).mockImplementation(async (_id, page) => {
      const from = page.before ? all.findIndex((run) => run.id === page.before!.id) + 1 : 0;
      return all.slice(from, from + page.limit);
    });
    const drawer = (refreshKey: number) => withConfirm(<MemoryRouter><RoutineHistoryDrawer routine={routine} refreshKey={refreshKey} onClose={vi.fn()} /></MemoryRouter>);
    const view = renderQuery(drawer(0));
    try {
      await userEvent.click(await screen.findByRole('button', { name: 'Load older runs' }));
      await screen.findByText('running');
      vi.mocked(api.routines.history).mockClear();
      let finish!: (rows: RoutineRun[]) => void;
      vi.mocked(api.routines.history).mockReturnValueOnce(new Promise((resolve) => { finish = resolve; }));
      view.rerender(drawer(1));
      const signal = vi.mocked(api.routines.history).mock.calls[0][2];
      act(() => { hidden = true; document.dispatchEvent(new Event('visibilitychange', { bubbles: true })); });
      expect(signal?.aborted).toBe(true);
      await act(async () => { finish(all.slice(0, 50)); });
      expect(api.routines.history).toHaveBeenCalledTimes(1);
      act(() => { hidden = false; document.dispatchEvent(new Event('visibilitychange', { bubbles: true })); });
      view.rerender(drawer(2));
      await waitFor(() => expect(api.routines.history).toHaveBeenCalledTimes(3));
    } finally { view.unmount(); visibility.mockRestore(); }
  });

  it('does not start history reads from a list response arriving after hide', async () => {
    vi.useFakeTimers();
    let hidden = false;
    const visibility = vi.spyOn(document, 'hidden', 'get').mockImplementation(() => hidden);
    // react-query's focus manager reads visibilityState.
    vi.spyOn(document, 'visibilityState', 'get').mockImplementation(() => hidden ? 'hidden' : 'visible');
    const view = renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);
    try {
      await act(async () => {});
      fireEvent.click(screen.getByText('Morning check'));
      await act(async () => {});
      let finish!: (rows: Routine[]) => void;
      vi.mocked(api.routines.list).mockReturnValueOnce(new Promise((resolve) => { finish = resolve; }));
      await act(async () => { await vi.advanceTimersByTimeAsync(5000); });
      vi.mocked(api.routines.history).mockClear();
      act(() => { hidden = true; document.dispatchEvent(new Event('visibilitychange', { bubbles: true })); });
      await act(async () => { finish([routine]); });
      expect(api.routines.history).not.toHaveBeenCalled();
      await act(async () => { hidden = false; document.dispatchEvent(new Event('visibilitychange', { bubbles: true })); });
      expect(api.routines.history).toHaveBeenCalled();
    } finally { view.unmount(); visibility.mockRestore(); }
  });

  it('pauses list and open-history requests when hidden and refreshes on return', async () => {
    vi.useFakeTimers();
    let hidden = false;
    const visibility = vi.spyOn(document, 'hidden', 'get').mockImplementation(() => hidden);
    // react-query's focus manager reads visibilityState.
    vi.spyOn(document, 'visibilityState', 'get').mockImplementation(() => hidden ? 'hidden' : 'visible');
    const view = renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);
    try {
      await act(async () => {});
      fireEvent.click(screen.getByText('Morning check'));
      await act(async () => {});
      expect(api.routines.history).toHaveBeenCalled();
      vi.mocked(api.routines.list).mockClear();
      vi.mocked(api.routines.history).mockClear();
      vi.mocked(api.webhookInboxes.list).mockClear();
      act(() => { hidden = true; document.dispatchEvent(new Event('visibilitychange', { bubbles: true })); });
      await act(async () => { await vi.advanceTimersByTimeAsync(15_000); });
      expect(api.routines.list).not.toHaveBeenCalled();
      expect(api.routines.history).not.toHaveBeenCalled();
      expect(api.webhookInboxes.list).not.toHaveBeenCalled();
      await act(async () => { hidden = false; document.dispatchEvent(new Event('visibilitychange', { bubbles: true })); });
      await act(async () => {});
      expect(api.routines.list).toHaveBeenCalledTimes(1);
      expect(api.webhookInboxes.list).toHaveBeenCalledTimes(1);
      // History resumes independently; a list refresh landing while that read
      // is in flight is caught up by the next poll.
      expect(api.routines.history).toHaveBeenCalled();
      const resumed = vi.mocked(api.routines.history).mock.calls.length;
      await act(async () => { await vi.advanceTimersByTimeAsync(5000); });
      expect(vi.mocked(api.routines.history).mock.calls.length).toBeGreaterThan(resumed);
    } finally { view.unmount(); visibility.mockRestore(); }
  });

  it('creates a targeted timeout routine and exposes every schedule form', async () => {
    const user = userEvent.setup();
    renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);
    await screen.findByText('Morning check');
    await user.click(screen.getByRole('button', { name: 'New routine' }));
    expect(screen.getByRole('dialog', { name: 'New routine' })).toBeInTheDocument();
    await user.type(screen.getByLabelText('Name'), 'Deploy check');
    await user.type(screen.getByLabelText('Prompt'), 'Check production');
    await user.click(screen.getByRole('combobox', { name: 'Project' }));
    await user.click(screen.getByRole('option', { name: '/repo' }));
    await user.click(screen.getByText('Session and model'));
    await waitFor(() => expect(screen.getByRole('combobox', { name: 'Agent' })).toBeEnabled());
    await user.click(screen.getByRole('combobox', { name: 'Agent' }));
    await user.click(screen.getByRole('option', { name: 'build' }));
    await user.click(screen.getByRole('combobox', { name: 'Model' }));
    await user.click(screen.getByRole('option', { name: 'openai/gpt-5.4' }));
    await user.selectOptions(screen.getByLabelText('Trigger'), 'once');
    expect(screen.getByLabelText('Run at')).toHaveAttribute('type', 'datetime-local');
    await user.selectOptions(screen.getByLabelText('Trigger'), 'cron');
    expect(screen.getByLabelText('Timezone')).toBeInTheDocument();
    await user.selectOptions(screen.getByLabelText('Trigger'), 'timeout');
    await user.clear(screen.getByLabelText('Minutes from now'));
    await user.type(screen.getByLabelText('Minutes from now'), '15');
    await user.click(screen.getByText('After a run'));
    await user.click(screen.getByLabelText('Delete after a successful run'));
    expect(screen.getByLabelText('Archive session after a successful run')).not.toBeChecked();
    await user.click(screen.getByLabelText('Archive session after a successful run'));
    await user.click(screen.getByRole('button', { name: 'Create routine' }));

    await waitFor(() => expect(api.routines.create).toHaveBeenCalledWith(expect.objectContaining({
      name: 'Deploy check', directory: '/repo', remoteId: 'local', agent: 'build', model: 'openai/gpt-5.4', sessionMode: 'new', sessionId: '', deleteAfterSuccess: true,
      schedule: { kind: 'timeout', timeoutMs: 900_000 },
      archiveSessionAfterSuccess: true,
      notifyOnSuccess: false, // successes stay out of the Inbox unless opted in
    })));
  }, 15_000);

  it('runs a new-session routine on its model’s platform, with that platform’s agents', async () => {
    const entry = (id: string, displayName: string) => ({ id, displayName, available: true, capabilities: { composer: true } }) as PlatformCapabilityEntry;
    vi.mocked(useMachinePlatforms).mockReturnValue([entry('opencode', 'OpenCode'), entry('claudecode', 'Claude Code')]);
    vi.mocked(api.prepareSession).mockResolvedValue({ platform: 'opencode', agents: [{ name: 'build' }], commands: [],
      models: { hasProviders: true, models: [{ platform: 'opencode', provider: 'openai', model: 'gpt-5.4' }, { platform: 'claudecode', provider: 'anthropic', model: 'sonnet' }] } } as never);
    const user = userEvent.setup();
    renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);
    await screen.findByText(routine.name);
    await user.click(screen.getByRole('button', { name: 'New routine' }));
    await user.type(screen.getByLabelText('Name'), 'Claude check');
    await user.type(screen.getByLabelText('Prompt'), 'Check it');
    await user.click(screen.getByRole('combobox', { name: 'Project' }));
    await user.click(screen.getByRole('option', { name: '/repo' }));
    await user.click(screen.getByText('Session and model'));
    expect(screen.queryByRole('combobox', { name: 'Platform' })).not.toBeInTheDocument();
    await waitFor(() => expect(screen.getByRole('combobox', { name: 'Model' })).toBeEnabled());
    await user.click(screen.getByRole('combobox', { name: 'Model' }));
    await user.click(await screen.findByRole('option', { name: /anthropic\/sonnet/ }));
    // The agents come from the model's platform.
    await waitFor(() => expect(api.prepareSession).toHaveBeenLastCalledWith({ directory: '/repo', remoteId: 'local', platform: 'claudecode' }));
    await user.click(screen.getByRole('button', { name: 'Create routine' }));
    await waitFor(() => expect(api.routines.create).toHaveBeenCalledWith(expect.objectContaining({ model: 'claudecode:anthropic/sonnet', sessionMode: 'new' })));
    expect(vi.mocked(api.routines.create).mock.calls[0][0]).not.toHaveProperty('platform');
    vi.mocked(useMachinePlatforms).mockReturnValue([]);
  }, 15_000);

  it('selects an existing project session and its host', async () => {
    vi.mocked(api.projects).mockResolvedValue([{ directory: '/repo', remoteId: 'box', remoteName: 'Build box', archived: false } as never]);
    vi.mocked(api.sessions).mockResolvedValue([
      { id: 'chosen', title: 'Release review', directory: '/repo', remoteId: 'box', remoteName: 'Build box', platform: 'r-box:opencode', archived: false } as never,
      { id: 'child', title: 'Subagent', directory: '/repo', remoteId: 'box', remoteName: 'Build box', parentId: 'chosen', archived: false } as never,
      { id: 'other', title: 'Other project', directory: '/other', remoteId: 'local', archived: false } as never,
    ]);
    const user = userEvent.setup();
    renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);
    await screen.findByText(routine.name);
    await user.click(screen.getByRole('button', { name: 'New routine' }));
    await user.type(screen.getByLabelText('Name'), 'Continue release');
    await user.type(screen.getByLabelText('Prompt'), 'Check release status');
    await user.click(screen.getByRole('combobox', { name: 'Project' }));
    await user.click(screen.getByRole('option', { name: '/repo · Build box' }));
    await user.click(screen.getByText('Session and model'));
    await user.selectOptions(screen.getByLabelText('Session'), 'existing');
    await waitFor(() => expect(api.sessions).toHaveBeenCalledWith(expect.objectContaining({ dir: '/repo' }), expect.anything()));
    await user.click(screen.getByRole('combobox', { name: 'Existing session' }));
    expect(screen.queryByRole('option', { name: 'Subagent · Build box' })).not.toBeInTheDocument();
    await user.click(await screen.findByRole('option', { name: 'Release review · Build box' }));
    await user.click(screen.getByRole('button', { name: 'Create routine' }));
    await waitFor(() => expect(api.routines.create).toHaveBeenCalledWith(expect.objectContaining({ sessionMode: 'existing', sessionId: 'chosen', remoteId: 'box' })));
    expect(api.agents).toHaveBeenCalledWith('chosen', undefined, 'r-box:opencode');
    expect(api.sessionModels).toHaveBeenCalledWith('chosen', 'r-box:opencode');
  }, 15_000);

  it.each([false, true])('filters disconnected models only with live provider data: %s', async (hasProviders) => {
    vi.mocked(api.prepareSession).mockResolvedValue({ agents: [], commands: [], models: { hasProviders, models: [{ provider: 'p', model: 'sol', isAvailable: false }] } } as never);
    const user = userEvent.setup();
    renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);
    await user.click(await screen.findByRole('button', { name: 'New routine' }));
    await user.click(screen.getByRole('combobox', { name: 'Project' }));
    await user.click(screen.getByRole('option', { name: '/repo' }));
    await user.click(screen.getByText('Session and model'));
    await waitFor(() => expect(screen.getByRole('combobox', { name: 'Agent' })).toBeEnabled());
    await user.click(screen.getByRole('combobox', { name: 'Model' }));
    if (hasProviders) {
      expect(screen.queryByRole('option', { name: /p\/sol/ })).not.toBeInTheDocument();
    } else {
      expect(screen.getByRole('option', { name: /p\/sol/ })).toBeInTheDocument();
    }
  });

  it.each(['fresh', 'existing'])('omits hidden lookup aliases from the %s session model list', async (mode) => {
    const models = { hasProviders: true, models: [{ provider: 'anthropic', model: 'opus' }, { provider: 'anthropic', model: 'claude-opus-4-7', hidden: true }] };
    vi.mocked(api.sessionModels).mockResolvedValue(models);
    vi.mocked(api.prepareSession).mockResolvedValue({ agents: [], commands: [], models } as never);
    const user = userEvent.setup();
    renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);
    await user.click(await screen.findByRole('button', { name: 'New routine' }));
    await user.click(screen.getByRole('combobox', { name: 'Project' }));
    await user.click(screen.getByRole('option', { name: '/repo' }));
    await user.click(screen.getByText('Session and model'));
    if (mode === 'existing') {
      await user.selectOptions(screen.getByLabelText('Session'), 'existing');
      await waitFor(() => expect(api.sessionModels).toHaveBeenCalled());
    }
    await waitFor(() => expect(screen.getByRole('combobox', { name: 'Model' })).toBeEnabled());
    await user.click(screen.getByRole('combobox', { name: 'Model' }));
    expect(await screen.findByRole('option', { name: 'anthropic/opus' })).toBeInTheDocument();
    expect(screen.queryByRole('option', { name: 'anthropic/claude-opus-4-7' })).not.toBeInTheDocument();
  });

  it('uses the shared controls and empty state', async () => {
    vi.mocked(api.routines.list).mockResolvedValue([]);
    const user = userEvent.setup();
    renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);

    const create = await screen.findByRole('button', { name: 'New routine' });
    expect(create).toHaveClass('oc-button', 'oc-button--accent');
    expect(await screen.findByRole('heading', { name: 'No routines yet' })).toBeVisible();

    await user.click(create);
    expect(screen.getByRole('button', { name: 'Cancel' })).toHaveClass('oc-button');
    expect(screen.getByRole('textbox', { name: 'Name' })).toHaveClass('oc-field');
    expect(screen.getByRole('textbox', { name: 'Prompt' })).toHaveClass('oc-field');
    expect(screen.getByRole('combobox', { name: 'Trigger' })).toHaveClass('oc-field');
  });

  it('keeps edited fields visible when project-session lookup fails', async () => {
    vi.mocked(api.sessions).mockRejectedValue(new Error('Project sessions unavailable'));
    const user = userEvent.setup();
    renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);
    await user.click(await screen.findByRole('button', { name: 'Settings' }));
    expect(await screen.findByRole('alert')).toHaveTextContent('Project sessions unavailable');
    expect(screen.getByRole('textbox', { name: 'Name' })).toHaveValue(routine.name);
    expect(screen.getByRole('textbox', { name: 'Prompt' })).toHaveValue(routine.prompt);
  });

  it('retains the stored agent and model when their catalog cannot load', async () => {
    vi.mocked(api.agents).mockRejectedValueOnce(new Error('Catalog unavailable'));
    const user = userEvent.setup();
    renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);
    await user.click(await screen.findByRole('button', { name: 'Settings' }));
    await user.click(screen.getByText('Session and model'));
    await waitFor(() => expect(screen.getByRole('combobox', { name: 'Agent' })).toBeEnabled());
    expect(screen.getByRole('combobox', { name: 'Agent' })).toHaveTextContent(routine.agent);
    expect(screen.getByRole('combobox', { name: 'Model' })).toHaveTextContent(routine.model);
  });

  it('keeps essentials visible and optional groups collapsed until opened', async () => {
    const user = userEvent.setup();
    renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);
    await user.click(await screen.findByRole('button', { name: 'New routine' }));
    for (const name of ['Name', 'Prompt', 'Project', 'Trigger', 'Enabled']) {
      expect(screen.getByLabelText(name)).toBeVisible();
    }
    for (const name of ['Session and model', 'After a run', 'Permissions']) {
      const summary = screen.getByText(name);
      expect(summary.closest('details')).not.toHaveAttribute('open');
      await user.click(summary);
      expect(summary.closest('details')).toHaveAttribute('open');
      await user.click(summary);
      expect(summary.closest('details')).not.toHaveAttribute('open');
    }
    expect(screen.getByLabelText('Session')).not.toBeVisible();
    expect(screen.getByLabelText('Archive session after a successful run')).not.toBeVisible();
    await user.click(screen.getByText('After a run'));
    await user.click(screen.getByLabelText('Archive session after a successful run'));
    await user.click(screen.getByText('After a run'));
    await user.click(screen.getByText('After a run'));
    expect(screen.getByLabelText('Archive session after a successful run')).toBeChecked();
  });

  it('keeps the form open while saving and restores focus after completion', async () => {
    let finish!: (value: Routine) => void;
    vi.mocked(api.routines.update).mockReturnValueOnce(new Promise((resolve) => { finish = resolve; }));
    const user = userEvent.setup();
    renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);
    const edit = await screen.findByRole('button', { name: 'Settings' });
    await user.click(edit);
    const actions = screen.getByRole('group', { name: 'Routine form actions' });
    await user.click(within(actions).getByRole('button', { name: 'Save changes' }));
    await waitFor(() => expect(api.routines.update).toHaveBeenCalled());
    expect(screen.getByRole('button', { name: 'Close routine history' })).toBeDisabled();
    expect(screen.getByRole('tab', { name: 'History' })).toBeDisabled();
    expect(screen.getByRole('textbox', { name: 'Name' })).toBeDisabled();
    expect(screen.getByRole('textbox', { name: 'Prompt' })).toBeDisabled();
    expect(within(actions).getByRole('button', { name: 'Cancel' })).toBeDisabled();
    await user.keyboard('{Escape}');
    await user.click(screen.getByTestId('routine-drawer-backdrop'));
    expect(screen.getByRole('dialog', { name: 'Morning check' })).toBeInTheDocument();
    await act(async () => finish(routine));
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
    expect(edit).toHaveFocus();
  });

  it('closes the form once saved even when the refresh fails', async () => {
    const user = userEvent.setup();
    renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);
    await user.click(await screen.findByRole('button', { name: 'Settings' }));
    vi.mocked(api.webhookInboxes.list).mockRejectedValueOnce(new Error('inboxes unavailable'));
    await user.click(within(screen.getByRole('group', { name: 'Routine form actions' })).getByRole('button', { name: 'Save changes' }));
    expect(await screen.findByText('inboxes unavailable')).toBeInTheDocument();
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Morning check' })).not.toBeInTheDocument());
  });

  it('shows missed timeout schedules as expired', async () => {
    vi.mocked(api.routines.list).mockResolvedValue([{ ...routine, enabled: false, expiredAt: Date.now() }]);
    renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);
    expect(await screen.findByText('expired')).toBeInTheDocument();
  });

  it.each(['/i/inbox/token', 'https://relay/i/inbox/token'])('lists inboxes and copies a full read-only webhook URL for %s', async (ingestionUrl) => {
    const user = userEvent.setup();
    const copy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue(undefined);
    vi.mocked(api.webhookInboxes.list).mockResolvedValue([{ ...inbox, ingestionUrl }]);
    renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);

    const routineRow = await screen.findByRole('row', { name: 'View Morning check history' });
    expect(screen.getByRole('columnheader', { name: 'Trigger' })).toBeInTheDocument();
    expect(within(routineRow).getByText('cron + webhook: forgejo')).toBeInTheDocument();
    await user.click(screen.getByRole('tab', { name: 'Webhook inboxes' }));
    const row = await screen.findByRole('row', { name: 'Manage forgejo inbox' });
    expect(within(row).getByText('Morning check')).toBeInTheDocument();
    expect(within(row).getByText('terminal: 1 · failure: 2')).toBeInTheDocument();
    await user.click(row);
    expect(screen.getByLabelText('Ingestion URL')).toHaveValue('https://relay/i/inbox/token');
    expect(screen.getByLabelText('Ingestion URL')).toHaveAttribute('readonly');
    await user.click(screen.getByRole('button', { name: 'Copy URL' }));
    expect(copy).toHaveBeenCalledWith('https://relay/i/inbox/token');
    // A subscriber jumps to the routine form.
    await user.click(screen.getByRole('button', { name: 'Morning check' }));
    expect(screen.getByRole('dialog', { name: 'Morning check' })).toBeInTheDocument();
  });

  it('opens the webhook inboxes tab from the URL', async () => {
    renderWithQuery(<MemoryRouter initialEntries={['/routines?tab=inboxes']}><Routines /></MemoryRouter>);

    expect(await screen.findByRole('heading', { name: 'No webhook inboxes yet' })).toBeInTheDocument();
    expect(screen.getByRole('tab', { name: 'Webhook inboxes' })).toHaveAttribute('aria-selected', 'true');
    expect(screen.queryByRole('button', { name: 'New routine' })).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'New inbox' })).toBeInTheDocument();
  });

  it('opens a specific webhook delivery from a pasted URL and clears its selection on close', async () => {
    const user = userEvent.setup();
    vi.mocked(api.webhookInboxes.list).mockResolvedValue([inbox]);
    vi.mocked(api.webhookInboxes.deliveries).mockResolvedValue([{
      deliveryId: 'old/1', accepted: true, acceptedAt: 1, attempts: 1, lastError: '', headers: '{}', body: 'Old payload', dispatches: [],
    }]);
    renderWithQuery(<MemoryRouter initialEntries={['/routines?delivery=old%2F1&inbox=inbox-1&tab=inboxes&remoteId=local']}><LocationProbe /><Routines /></MemoryRouter>);

    const drawer = await screen.findByRole('dialog', { name: 'Inbox: forgejo' });
    expect(await within(drawer).findByText('Old payload')).toBeVisible();
    expect(api.webhookInboxes.deliveries).toHaveBeenCalledWith('inbox-1', expect.any(AbortSignal), 'old/1');
    await user.click(within(drawer).getByRole('button', { name: 'Close webhook drawer' }));
    await waitFor(() => {
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
      expect(screen.getByTestId('location')).toHaveTextContent('/routines?tab=inboxes&remoteId=local');
    });
  });

  it('keeps a new inbox draft when browser history opens an existing inbox', async () => {
    const user = userEvent.setup();
    vi.mocked(api.webhookInboxes.list).mockResolvedValue([inbox]);
    renderWithQuery(<MemoryRouter initialEntries={['/routines?tab=inboxes', '/routines?tab=inboxes&inbox=inbox-1']} initialIndex={0}><LocationProbe /><Routines /></MemoryRouter>);
    await user.click(await screen.findByRole('button', { name: 'New inbox' }));
    const form = await screen.findByRole('dialog', { name: 'New webhook inbox' });
    await user.type(within(form).getByLabelText('Name'), 'Draft name');
    fireEvent.click(screen.getByText('Forward'));
    expect(screen.getByTestId('location')).toHaveTextContent('inbox=inbox-1');
    expect(within(form).getByLabelText('Name')).toHaveValue('Draft name');
    await user.click(within(form).getByRole('button', { name: 'Close webhook drawer' }));
    await user.click(await screen.findByRole('button', { name: 'Discard changes' }));
    expect(await screen.findByRole('dialog', { name: 'Inbox: forgejo' })).toBeVisible();
  });

  it('keeps a pending replay locked across delivery navigation', async () => {
    const user = userEvent.setup();
    vi.spyOn(window, 'confirm').mockReturnValueOnce(true);
    vi.mocked(api.webhookInboxes.list).mockResolvedValue([inbox]);
    vi.mocked(api.webhookInboxes.deliveries).mockImplementation(async (_id, _signal, deliveryId) => [{
      deliveryId: deliveryId ?? 'd1', accepted: true, acceptedAt: 1, attempts: 1, lastError: '', headers: '{}', body: 'payload', dispatches: [],
    }]);
    let finish!: (value: { deliveryId: string }) => void;
    vi.mocked(api.webhookInboxes.redeliver).mockReturnValueOnce(new Promise((resolve) => { finish = resolve; }));
    renderWithQuery(<MemoryRouter initialEntries={['/routines?tab=inboxes&inbox=inbox-1&delivery=d1']}><Routines /></MemoryRouter>);
    const drawer = await screen.findByRole('dialog', { name: 'Inbox: forgejo' });
    await user.click(await within(drawer).findByRole('button', { name: 'Redeliver' }));
    await user.click(within(drawer).getByRole('link', { name: 'Recent deliveries' }));
    await user.click(await within(drawer).findByText('received'));
    expect(await within(drawer).findByRole('button', { name: 'Redeliver' })).toBeDisabled();
    expect(api.webhookInboxes.redeliver).toHaveBeenCalledTimes(1);
    finish({ deliveryId: 'replay-1' });
    expect(await within(drawer).findByRole('link', { name: 'View replay' })).toHaveAttribute('href', '/routines?tab=inboxes&inbox=inbox-1&delivery=replay-1');
  });

  it('does not open a creation form for an unavailable webhook inbox link', async () => {
    renderWithQuery(<MemoryRouter initialEntries={['/routines?tab=inboxes&inbox=missing']}><Routines /></MemoryRouter>);
    expect(await screen.findByRole('alert')).toHaveTextContent('This webhook inbox is unavailable.');
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  });

  it('subscribes a routine to an inbox with filters and moves it between inboxes', async () => {
    const user = userEvent.setup();
    const other = { ...inbox, id: 'inbox-2', name: 'github', subscriptions: [] };
    vi.mocked(api.webhookInboxes.list).mockResolvedValue([inbox, other]);
    renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);
    await screen.findByText('Morning check');
    await user.click(screen.getByRole('button', { name: 'Settings' }));
    expect(screen.getByLabelText('Trigger')).toHaveValue('webhook:inbox-1');
    expect(screen.getByLabelText('Header conditions 1 header')).toHaveValue('x-forgejo-event');
    await user.selectOptions(screen.getByLabelText('Trigger'), 'webhook:inbox-2');
    await user.click(screen.getByRole('button', { name: 'Add JSON pointer' }));
    await user.type(screen.getByLabelText('Body conditions 2 JSON pointer'), '/draft');
    await user.selectOptions(screen.getByLabelText('Body conditions 2 operator'), 'missing');
    await user.click(screen.getByRole('button', { name: 'Remove header conditions 1' }));
    await user.click(screen.getByRole('button', { name: 'Save changes' }));

    await waitFor(() => expect(api.webhookInboxes.subscribe).toHaveBeenCalledWith('inbox-2', { routineId: routine.id, headerPredicates: '{}', jsonPredicates: '{"/action":{"oneOf":["opened","synchronized"]},"/draft":{"exists":false}}' }));
    expect(api.webhookInboxes.unsubscribe).toHaveBeenCalledWith('inbox-1', routine.id);
    // A webhook trigger replaces the schedule.
    expect(vi.mocked(api.routines.update).mock.calls[0][1].schedule).toEqual({ kind: 'none' });
  });

  it('retries a failed subscription on the routine it already created', async () => {
    const user = userEvent.setup();
    vi.mocked(api.webhookInboxes.list).mockResolvedValue([{ ...inbox, subscriptions: [] }]);
    vi.mocked(api.routines.create).mockResolvedValue({ ...routine, id: 'routine-new', name: 'Deploy hook' });
    vi.mocked(api.webhookInboxes.subscribe).mockRejectedValueOnce(new Error('subscription failed'));
    renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);
    await screen.findByText('Morning check');
    await user.click(screen.getByRole('button', { name: 'New routine' }));
    await user.type(screen.getByLabelText('Name'), 'Deploy hook');
    await user.type(screen.getByLabelText('Prompt'), 'Check it');
    await user.click(screen.getByRole('combobox', { name: 'Project' }));
    await user.click(screen.getByRole('option', { name: '/repo' }));
    await user.selectOptions(screen.getByLabelText('Trigger'), 'webhook:inbox-1');
    await user.click(screen.getByRole('button', { name: 'Create routine' }));
    expect(await screen.findByText('subscription failed')).toBeInTheDocument();

    // The routine exists now: the retry saves it instead of creating a second.
    await user.click(screen.getByRole('button', { name: 'Save changes' }));
    await waitFor(() => expect(api.webhookInboxes.subscribe).toHaveBeenCalledTimes(2));
    expect(api.routines.create).toHaveBeenCalledTimes(1);
    expect(api.routines.update).toHaveBeenCalledWith('routine-new', expect.objectContaining({ name: 'Deploy hook' }));
    expect(vi.mocked(api.webhookInboxes.subscribe).mock.calls[1][0]).toBe('inbox-1');
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
  });

  it('removes the subscription when the trigger is cleared', async () => {
    const user = userEvent.setup();
    vi.mocked(api.webhookInboxes.list).mockResolvedValue([inbox]);
    renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);
    await screen.findByText('Morning check');
    await user.click(screen.getByRole('button', { name: 'Settings' }));
    await user.selectOptions(screen.getByLabelText('Trigger'), 'none');
    expect(screen.queryByLabelText('Header conditions 1 header')).not.toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Save changes' }));
    await waitFor(() => expect(api.webhookInboxes.unsubscribe).toHaveBeenCalledWith('inbox-1', routine.id));
    expect(api.webhookInboxes.subscribe).not.toHaveBeenCalled();
  });

  it('shortens project paths in the table', async () => {
    vi.mocked(api.routines.list).mockResolvedValue([{ ...routine, directory: '/Users/dries/src/ocman' }]);
    renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);

    const project = await screen.findByText('src/ocman');
    expect(project).toHaveAttribute('title', '/Users/dries/src/ocman');
    expect(screen.queryByText('/Users/dries/src/ocman')).not.toBeInTheDocument();
  });

  it('clears project-specific agent and model selections when changing projects', async () => {
    vi.mocked(api.projects).mockResolvedValue([{ directory: '/repo', archived: false }, { directory: '/other', archived: false }] as never);
    const user = userEvent.setup();
    renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);
    await user.click(await screen.findByRole('button', { name: 'Settings' }));
    await user.click(screen.getByRole('combobox', { name: 'Project' }));
    await user.click(screen.getByRole('option', { name: '/other' }));
    expect(screen.getByRole('combobox', { name: 'Agent' })).toHaveTextContent('Default agent');
    expect(screen.getByRole('combobox', { name: 'Model' })).toHaveTextContent('Default model');
  });

  it('opens history from the row and the settings tab from Settings', async () => {
    const user = userEvent.setup();
    renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);
    const row = (await screen.findByText(routine.name)).closest('tr')!;
    expect(screen.getByRole('columnheader', { name: 'Actions' })).toBeInTheDocument();
    expect(screen.getByRole('columnheader', { name: 'Last run' })).toBeInTheDocument();
    expect(screen.queryByRole('columnheader', { name: 'Next run' })).not.toBeInTheDocument();
    const runButton = within(row).getByRole('button', { name: 'Run' });
    expect(runButton.querySelector('i')).toHaveClass('bi-play-fill');
    expect(within(row).getByRole('button', { name: 'Settings' }).querySelector('i')).toHaveClass('bi-gear');
    expect(within(row).getByRole('button', { name: 'Delete' }).querySelector('i')).toHaveClass('bi-trash');
    runButton.focus();
    await user.keyboard('{Enter}');
    await waitFor(() => expect(api.routines.run).toHaveBeenCalledWith(routine.id));
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    await user.click(row);
    expect(screen.getByRole('dialog', { name: 'Morning check' })).toBeInTheDocument();
    expect(screen.getByText(/^Next run: /)).toHaveTextContent(`Next run: ${formatDateTimeShort(routine.nextDueAt)}`);
    expect(screen.getByRole('link', { name: 'Open' })).toHaveAttribute('href', '/session/session-1?platform=opencode');
    expect(screen.queryByLabelText('Name')).not.toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Close routine history' }));
    await user.click(within(row).getByRole('button', { name: 'Settings' }));
    expect(screen.getByRole('tab', { name: 'Settings' })).toHaveAttribute('aria-selected', 'true');
    expect(screen.getByText('Session and model').closest('details')).not.toHaveAttribute('open');
    await user.click(screen.getByText('Session and model'));
    await user.click(screen.getByText('After a run'));
    expect(screen.getByRole('combobox', { name: 'Agent' })).toHaveTextContent('plan');
    expect(screen.getByRole('combobox', { name: 'Model' })).toHaveTextContent('anthropic/claude-sonnet-4');
    expect(screen.getByLabelText('Cron expression')).toHaveValue('0 9 * * *');
    expect(screen.getByLabelText('Archive session after a successful run')).toBeChecked();
    await user.click(screen.getByLabelText('Archive session after a successful run'));
    expect(screen.getByLabelText(/Notify in the Inbox after a successful run/)).toBeChecked();
    await user.click(screen.getByLabelText(/Notify in the Inbox after a successful run/));
    expect(screen.queryByRole('heading', { name: 'History' })).not.toBeInTheDocument();
    await user.clear(screen.getByLabelText('Name'));
    await user.type(screen.getByLabelText('Name'), 'Renamed');
    await user.click(screen.getByRole('button', { name: 'Save changes' }));
    await waitFor(() => expect(api.routines.update).toHaveBeenCalledWith(routine.id, expect.objectContaining({ name: 'Renamed', archiveSessionAfterSuccess: false, notifyOnSuccess: false })));
  });

  it('confirms before deleting a routine', async () => {
    const user = userEvent.setup();
    renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);
    const row = (await screen.findByText(routine.name)).closest('tr')!;

    await user.click(within(row).getByRole('button', { name: 'Delete' }));
    const dialog = () => within(screen.getByRole('dialog', { name: 'Delete "Morning check"?' }));
    const cancel = dialog().getByRole('button', { name: 'Cancel' });
    expect(cancel).toHaveFocus();
    await user.click(cancel);
    expect(api.routines.remove).not.toHaveBeenCalled();
    await user.click(within(row).getByRole('button', { name: 'Delete' }));
    await user.click(dialog().getByRole('button', { name: 'Delete routine' }));
    await waitFor(() => expect(api.routines.remove).toHaveBeenCalledWith(routine.id));
  });

  it('protects dirty settings even when closing from the history tab', async () => {
    const user = userEvent.setup();
    renderWithQuery(<MemoryRouter initialEntries={['/routines?routine=routine-1&view=settings']}><LocationProbe /><Routines /></MemoryRouter>);
    fireEvent.change(await screen.findByLabelText('Prompt'), { target: { value: 'Unsaved prompt' } });
    await user.click(screen.getByRole('tab', { name: 'History' }));
    await user.click(screen.getByRole('button', { name: 'Close routine history' }));
    const discard = () => within(screen.getByRole('dialog', { name: 'Discard unsaved changes?' }));
    await user.click(discard().getByRole('button', { name: 'Keep editing' }));
    expect(screen.getByRole('tab', { name: 'History' })).toHaveAttribute('aria-selected', 'true');
    await user.click(screen.getByRole('tab', { name: 'Settings' }));
    expect(screen.getByLabelText('Prompt')).toHaveValue('Unsaved prompt');
    await user.click(screen.getByRole('button', { name: 'Close routine history' }));
    await user.click(discard().getByRole('button', { name: 'Discard changes' }));
    await waitFor(() => expect(screen.getByTestId('location')).toHaveTextContent(/^\/routines$/));
  });

  it('guards an unsaved new routine until its edits are reverted or discarded', async () => {
    const user = userEvent.setup();
    renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);
    await user.click(screen.getByRole('button', { name: 'New routine' }));
    const editor = () => within(screen.getByRole('dialog', { name: 'New routine' }));
    const attemptUnload = () => window.dispatchEvent(new Event('beforeunload', { cancelable: true }));
    expect(attemptUnload()).toBe(true);
    fireEvent.change(editor().getByLabelText('Prompt'), { target: { value: 'Unsaved prompt' } });
    expect(attemptUnload()).toBe(false);
    await user.click(editor().getByRole('button', { name: 'Cancel' }));
    const discard = within(screen.getByRole('dialog', { name: 'Discard unsaved changes?' }));
    await user.click(discard.getByRole('button', { name: 'Keep editing' }));
    expect(editor().getByLabelText('Prompt')).toHaveValue('Unsaved prompt');
    await user.clear(editor().getByLabelText('Prompt'));
    expect(attemptUnload()).toBe(true);
    await user.click(editor().getByRole('button', { name: 'Close routine form' }));
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  });

  it('changes only owned query parameters when switching main tabs', async () => {
    const user = userEvent.setup();
    renderWithQuery(<MemoryRouter initialEntries={['/routines?remoteId=local&tag=a&tag=b&routine=missing&view=stats']}><LocationProbe /><Routines /></MemoryRouter>);
    await user.click(screen.getByRole('tab', { name: 'Webhook inboxes' }));
    expect(screen.getByTestId('location')).toHaveTextContent('/routines?remoteId=local&tag=a&tag=b&tab=inboxes');
    await user.click(screen.getByRole('tab', { name: 'Routines' }));
    expect(screen.getByTestId('location')).toHaveTextContent(/^\/routines\?remoteId=local&tag=a&tag=b$/);
  });

  it('surfaces load and action errors', async () => {
    vi.mocked(api.routines.list).mockRejectedValueOnce(new Error('load failed'));
    const { unmount } = renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);
    expect(await screen.findByRole('alert')).toHaveTextContent('load failed');
    unmount();

    vi.mocked(api.routines.list).mockResolvedValue([routine]);
    vi.mocked(api.routines.run).mockRejectedValueOnce(new Error('run failed'));
    const user = userEvent.setup();
    renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);
    await user.click(await screen.findByRole('button', { name: 'Run' }));
    expect(await screen.findByText('run failed')).toBeInTheDocument();
  });

  it('preserves an explicit local target', async () => {
    const user = userEvent.setup();
    renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);
    await screen.findByText(routine.name);
    await user.click(screen.getByRole('button', { name: 'Settings' }));
    await user.click(screen.getByRole('button', { name: 'Save changes' }));
    await waitFor(() => expect(api.routines.update).toHaveBeenCalledWith(routine.id, expect.objectContaining({ remoteId: 'local' })));
  });

  const mkRun = (id: string, createdAt: number, extra: Partial<RoutineRun> = {}): RoutineRun => ({ id, routineId: routine.id, routineUpdatedAt: 1, routineName: routine.name, prompt: '', directory: '/repo', remoteId: 'local', agent: '', model: '', sessionMode: 'new', targetSessionId: '', trigger: 'manual', state: 'success', occurrenceAt: createdAt, createdAt, ...extra });
  const requestCount = () => [api.routines.list, api.routines.history, api.projects, api.webhookInboxes.list].reduce((sum, fn) => sum + vi.mocked(fn).mock.calls.length, 0);

  it('refreshes routines and their latest run every five seconds while mounted', async () => {
    vi.useFakeTimers();
    vi.mocked(api.routines.list).mockResolvedValue([{ ...routine, latestRun: mkRun('run-1', 1_000, { state: 'running' }) }]);
    const { unmount } = renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);
    await act(async () => {});
    expect(api.routines.list).toHaveBeenCalledTimes(1);
    expect(screen.getByText('running')).toBeInTheDocument();

    vi.mocked(api.routines.list).mockResolvedValue([{ ...routine, latestRun: mkRun('run-1', 1_000, { state: 'success' }) }]);
    await act(async () => { await vi.advanceTimersByTimeAsync(5_000); });

    expect(api.routines.list).toHaveBeenCalledTimes(2);
    expect(screen.getByText('success')).toBeInTheDocument();
    unmount();
    await act(async () => { await vi.advanceTimersByTimeAsync(5_000); });
    expect(api.routines.list).toHaveBeenCalledTimes(2);
  });

  it.each([1, 25])('polls with a constant request count and no history fetches for %i routines', async (count) => {
    vi.useFakeTimers();
    vi.mocked(api.routines.list).mockResolvedValue(Array.from({ length: count }, (_, i) => ({ ...routine, id: `r-${i}`, name: `Routine ${i}`, latestRun: mkRun(`run-${i}`, 1_000) })));
    renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);
    await act(async () => {});
    await act(async () => { await vi.advanceTimersByTimeAsync(10_000); });
    expect(api.routines.list).toHaveBeenCalledTimes(3);
    // routines + inboxes per cycle, whatever the routine count; projects only feed the form.
    expect(requestCount()).toBe(6);
    expect(api.routines.history).not.toHaveBeenCalled();
    expect(api.projects).not.toHaveBeenCalled();
  });

  it('loads projects when the form opens', async () => {
    const user = userEvent.setup();
    renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);
    await screen.findByText(routine.name);
    expect(api.projects).not.toHaveBeenCalled();
    await user.click(screen.getByRole('button', { name: 'New routine' }));
    await user.click(screen.getByRole('combobox', { name: 'Project' }));
    expect(await screen.findByRole('option', { name: '/repo' })).toBeInTheDocument();
    expect(api.projects).toHaveBeenCalledTimes(1);
  });

  it('shows status and Last run from the latest run for empty, active, completed and failed routines', async () => {
    vi.mocked(api.routines.list).mockResolvedValue([
      { ...routine, latestRun: mkRun('a', 3_000_000, { startedAt: 4_000_000, state: 'failure', error: 'boom' }) },
      { ...routine, id: 'queued', name: 'Queued', latestRun: mkRun('b', 5_000_000, { state: 'running' }) },
      { ...routine, id: 'done', name: 'Done', latestRun: mkRun('c', 6_000_000, { startedAt: 6_500_000 }) },
      { ...routine, id: 'never', name: 'Never' },
      { ...routine, id: 'off', name: 'Off', enabled: false },
    ]);
    renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);
    const cells = async (name: string) => (await screen.findByText(name)).closest('tr')!.children;
    expect((await cells('Morning check'))[4]).toHaveTextContent(formatDateTimeShort(4_000_000));
    expect((await cells('Morning check'))[5]).toHaveTextContent('failure');
    expect((await cells('Queued'))[4]).toHaveTextContent(formatDateTimeShort(5_000_000));
    expect((await cells('Queued'))[5]).toHaveTextContent('running');
    expect((await cells('Done'))[5]).toHaveTextContent('success');
    expect((await cells('Never'))[4]).toHaveTextContent(/^-$/);
    expect((await cells('Never'))[5]).toHaveTextContent('ready');
    expect((await cells('Off'))[5]).toHaveTextContent('disabled');
    expect(api.routines.history).not.toHaveBeenCalled();
  });

  it('pages the open history and keeps older runs across refreshes', async () => {
    const user = userEvent.setup();
    const all = Array.from({ length: 60 }, (_, i) => mkRun(`run-${String(60 - i).padStart(2, '0')}`, 100_000 - i * 1_000));
    vi.mocked(api.routines.history).mockImplementation(async (_id, page) => {
      const from = page.before ? all.findIndex((run) => run.id === page.before!.id) + 1 : 0;
      return all.slice(from, from + page.limit);
    });
    renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);
    await user.click(await screen.findByRole('row', { name: 'View Morning check history' }));
    const dialog = screen.getByRole('dialog', { name: 'Morning check' });
    await waitFor(() => expect(within(dialog).getAllByText('manual')).toHaveLength(50));
    expect(api.routines.history).toHaveBeenCalledWith(routine.id, { limit: 50 }, expect.any(AbortSignal));
    expect(within(dialog).getAllByText('manual')).toHaveLength(50);

    await user.click(within(dialog).getByRole('button', { name: 'Load older runs' }));
    await waitFor(() => expect(within(dialog).getAllByText('manual')).toHaveLength(60));
    expect(api.routines.history).toHaveBeenLastCalledWith(routine.id, { limit: 50, before: all[49] });
    expect(within(dialog).queryByRole('button', { name: 'Load older runs' })).not.toBeInTheDocument();

    // A manual run refreshes the newest page: the new head run appears and the older runs stay.
    all.unshift(mkRun('run-61', 200_000, { trigger: 'schedule', state: 'running' }));
    fireEvent.click(screen.getByRole('button', { name: 'Run', hidden: true }));
    await waitFor(() => expect(within(dialog).getByText('running')).toBeInTheDocument());
    expect(api.routines.run).toHaveBeenCalledWith(routine.id);
    expect(within(dialog).getAllByText('manual')).toHaveLength(60);
  });

  it('refreshes the open drawer without dropping loaded older runs', async () => {
    vi.useFakeTimers();
    const all = Array.from({ length: 55 }, (_, i) => mkRun(`run-${String(55 - i).padStart(2, '0')}`, 100_000 - i * 1_000));
    vi.mocked(api.routines.history).mockImplementation(async (_id, page) => {
      const from = page.before ? all.findIndex((run) => run.id === page.before!.id) + 1 : 0;
      return all.slice(from, from + page.limit);
    });
    renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);
    await act(async () => {});
    fireEvent.click(screen.getByText(routine.name).closest('tr')!);
    await act(async () => {});
    const dialog = screen.getByRole('dialog', { name: 'Morning check' });
    fireEvent.click(within(dialog).getByRole('button', { name: 'Load older runs' }));
    await act(async () => {});
    expect(within(dialog).getAllByText('manual')).toHaveLength(55);

    all.unshift(mkRun('run-56', 200_000, { trigger: 'schedule', state: 'running' }));
    await act(async () => { await vi.advanceTimersByTimeAsync(5_000); });
    expect(within(dialog).getByText('running')).toBeInTheDocument();
    expect(within(dialog).getAllByText('manual')).toHaveLength(55);
    expect(within(dialog).getAllByRole('row')).toHaveLength(57);
  });

  it('keeps a slow history response instead of refetching over it', async () => {
    vi.useFakeTimers();
    let resolve!: (runs: RoutineRun[]) => void;
    vi.mocked(api.routines.history).mockImplementationOnce(() => new Promise((done) => { resolve = done; }));
    renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);
    await act(async () => {});
    fireEvent.click(screen.getByText(routine.name).closest('tr')!);
    await act(async () => { await vi.advanceTimersByTimeAsync(15_000); });
    expect(api.routines.list).toHaveBeenCalledTimes(4);
    expect(api.routines.history).toHaveBeenCalledTimes(1);

    await act(async () => { resolve([mkRun('slow', 1_000, { state: 'failure' })]); });
    expect(within(screen.getByRole('dialog', { name: 'Morning check' })).getByText('failure')).toBeInTheDocument();
    await act(async () => { await vi.advanceTimersByTimeAsync(5_000); });
    expect(api.routines.history).toHaveBeenCalledTimes(2);
  });

  it('resets to the newest page when more than a page of runs arrives, keeping paging contiguous', async () => {
    vi.useFakeTimers();
    let all = Array.from({ length: 60 }, (_, i) => mkRun(`old-${String(60 - i).padStart(3, '0')}`, 100_000 - i * 1_000));
    vi.mocked(api.routines.history).mockImplementation(async (_id, page) => {
      const from = page.before ? all.findIndex((run) => run.id === page.before!.id) + 1 : 0;
      return all.slice(from, from + page.limit);
    });
    renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);
    await act(async () => {});
    fireEvent.click(screen.getByText(routine.name).closest('tr')!);
    await act(async () => {});
    const dialog = screen.getByRole('dialog', { name: 'Morning check' });
    fireEvent.click(within(dialog).getByRole('button', { name: 'Load older runs' }));
    await act(async () => {});
    expect(within(dialog).getAllByText('manual')).toHaveLength(60);
    expect(within(dialog).queryByRole('button', { name: 'Load older runs' })).not.toBeInTheDocument();

    // 70 new runs: the newest page no longer overlaps what is shown.
    all = [...Array.from({ length: 70 }, (_, i) => mkRun(`new-${String(70 - i).padStart(3, '0')}`, 300_000 - i * 1_000, { trigger: 'schedule' })), ...all];
    await act(async () => { await vi.advanceTimersByTimeAsync(5_000); });
    expect(within(dialog).getAllByText('schedule')).toHaveLength(50);
    expect(within(dialog).queryByText('manual')).not.toBeInTheDocument();
    fireEvent.click(within(dialog).getByRole('button', { name: 'Load older runs' }));
    await act(async () => {});
    expect(api.routines.history).toHaveBeenLastCalledWith(routine.id, { limit: 50, before: all[49] });
    expect(within(dialog).getAllByText('schedule')).toHaveLength(70);
    expect(within(dialog).getAllByText('manual')).toHaveLength(30);
  });

  it('updates retained older runs that were still running, then stops refetching them', async () => {
    vi.useFakeTimers();
    let all = Array.from({ length: 60 }, (_, i) => mkRun(`run-${String(60 - i).padStart(2, '0')}`, 100_000 - i * 1_000, { state: 'running' }));
    vi.mocked(api.routines.history).mockImplementation(async (_id, page) => {
      const from = page.before ? all.findIndex((run) => run.id === page.before!.id) + 1 : 0;
      return all.slice(from, from + page.limit);
    });
    renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);
    await act(async () => {});
    fireEvent.click(screen.getByText(routine.name).closest('tr')!);
    await act(async () => {});
    const dialog = screen.getByRole('dialog', { name: 'Morning check' });
    fireEvent.click(within(dialog).getByRole('button', { name: 'Load older runs' }));
    await act(async () => {});
    expect(within(dialog).getAllByText('running')).toHaveLength(60);

    // Everything settles; the oldest run (outside the newest page) fails with a linked session.
    all = all.map((run) => run.id === 'run-01' ? { ...run, state: 'failure', error: 'agent stopped', platform: 'opencode', sessionId: 'late-session' } : { ...run, state: 'success' });
    vi.mocked(api.routines.history).mockClear();
    await act(async () => { await vi.advanceTimersByTimeAsync(5_000); });
    expect(within(dialog).queryByText('running')).not.toBeInTheDocument();
    expect(within(dialog).getByText('failure')).toBeInTheDocument();
    expect(within(dialog).getByText('agent stopped')).toBeInTheDocument();
    expect(within(dialog).getByRole('link', { name: 'Open' })).toHaveAttribute('href', '/session/late-session?platform=opencode');
    expect(api.routines.history).toHaveBeenCalledTimes(2);
    expect(api.routines.history).toHaveBeenLastCalledWith(routine.id, { limit: 50, before: expect.objectContaining({ id: 'run-11' }) }, expect.any(AbortSignal));

    await act(async () => { await vi.advanceTimersByTimeAsync(5_000); });
    expect(api.routines.history).toHaveBeenCalledTimes(3);
    expect(within(dialog).getAllByRole('row')).toHaveLength(61);
  });

  it('shows a history load error inside the drawer', async () => {
    vi.mocked(api.routines.history).mockRejectedValue(new Error('history failed'));
    const user = userEvent.setup();
    renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);
    await user.click(await screen.findByRole('row', { name: 'View Morning check history' }));
    expect(await within(screen.getByRole('dialog', { name: 'Morning check' })).findByRole('alert')).toHaveTextContent('history failed');
  });

  it('updates Next run in the open drawer when the list refreshes', async () => {
    vi.useFakeTimers();
    renderWithQuery(<MemoryRouter><Routines /></MemoryRouter>);
    await act(async () => {});
    fireEvent.click(screen.getByText(routine.name).closest('tr')!);
    expect(screen.getByText(/^Next run: /)).toHaveTextContent(`Next run: ${formatDateTimeShort(2_000_000)}`);

    vi.mocked(api.routines.list).mockResolvedValue([{ ...routine, nextDueAt: 9_000_000 }]);
    await act(async () => { await vi.advanceTimersByTimeAsync(5_000); });
    expect(screen.getByText(/^Next run: /)).toHaveTextContent(`Next run: ${formatDateTimeShort(9_000_000)}`);

    vi.mocked(api.routines.list).mockResolvedValue([{ ...routine, nextDueAt: 0 }]);
    await act(async () => { await vi.advanceTimersByTimeAsync(5_000); });
    expect(screen.getByText(/^Next run: /)).toHaveTextContent(/^Next run: -$/);
  });
});
