// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { act, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import { api, type CapabilitiesResponse } from '../lib/api';
import { queryClient } from '../lib/queryClient';
import { pullRequestsApi, type PullRequestRow } from '../lib/pullRequestsApi';
import * as upstream from '../lib/upstreamApi';
import { PullRequests } from './PullRequests';

const mocks = vi.hoisted(() => ({ updated: [] as (() => void)[] }));
vi.mock('../lib/headerContext', () => ({ usePageTitle: vi.fn() }));
vi.mock('../lib/useCapabilities', async (original) => ({ ...(await original<typeof import('../lib/useCapabilities')>()), useLocalAccess: () => true, useMultiHost: () => false }));
vi.mock('../lib/useConfirm', () => ({ useConfirm: () => vi.fn() }));
vi.mock('../lib/useGlobalEvents', async (original) => ({ ...(await original<typeof import('../lib/useGlobalEvents')>()), onPRMetadataUpdated: (cb: () => void) => { mocks.updated.push(cb); return () => undefined; } }));

const session = (over = {}) => ({ platform: 'opencode', sessionId: 's1', title: 'Work', directory: '/code/.worktrees/viewer/topic', remoteId: 'local', watching: false, reachable: true, ...over });
const box = session({ platform: 'r-box:opencode', sessionId: 's2', directory: '/srv/viewer', remoteId: 'box', remoteName: 'Box' });
const row = (over: Partial<PullRequestRow> = {}, mergeable = true) => ({
  remote: { remote: '', host: 'github.com', type: 'github', repo: 'acme/viewer' }, number: 7, nextStep: 'needs', sessions: [session()],
  checks: { state: 'failure', failing: 1, total: 1, done: 1 },
  pr: { number: 7, title: 'Change', status: 'open', url: 'https://github.com/acme/viewer/pull/7', updatedAt: new Date().toISOString(), mergeable, headSha: 'abc', branch: 'topic' }, ...over,
}) as unknown as PullRequestRow;
const started = { childSessionId: 'new', mode: 'worktree' as const, platform: 'opencode', remoteId: 'local' };
const repository = { host: 'github.com', repo: 'acme/viewer' };

const list = vi.spyOn(pullRequestsApi, 'list');
const handle = vi.spyOn(upstream, 'postHandle');
const prepare = vi.spyOn(api, 'prepareSession');
const cached = vi.spyOn(api, 'cachedModels');
const capabilities = vi.spyOn(api, 'capabilities');
const rows = (...pullRequests: PullRequestRow[]) => list.mockResolvedValue({ pullRequests, unavailableMachines: [], refreshing: false });
const models = (...names: string[]) => ({ platform: 'opencode', agents: [], commands: [], models: { hasProviders: true, models: names.map((model) => ({ provider: 'acme', model, platform: 'opencode', isAvailable: true, reasoning: ['low', 'high'] })) } }) as never;

function show() {
  render(<QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}><MemoryRouter><PullRequests /></MemoryRouter></QueryClientProvider>);
}
async function choose(label: string) {
  await userEvent.click(await screen.findByRole('button', { name: 'Actions for acme/viewer#7' }));
  await userEvent.click(screen.getByRole('menuitem', { name: `${label}…` }));
  return screen.findByRole('dialog', { name: label });
}
const start = () => userEvent.click(screen.getByRole('button', { name: 'Start session' }));

beforeEach(() => { vi.clearAllMocks(); queryClient.clear(); mocks.updated.length = 0; capabilities.mockResolvedValue({ platforms: [] }); prepare.mockResolvedValue(models('fast', 'smart')); cached.mockResolvedValue(models('fast', 'smart')); handle.mockResolvedValue(started); });

describe('fixing a PR from the list', () => {
  it.each([
    ['failing checks', row(), ['Resolve conflicts…']],
    ['a conflict', row({ checks: undefined }, false), ['Fix failing checks…']],
  ])('offers what applies to %s', async (_, pr, disabled) => {
    rows(pr);
    show();
    await userEvent.click(await screen.findByRole('button', { name: 'Actions for acme/viewer#7' }));
    const items = screen.getAllByRole('menuitem');
    expect(items.map((item) => item.textContent)).toEqual(['Address feedback…', 'Fix failing checks…', 'Resolve conflicts…']);
    expect(items.filter((item) => item.hasAttribute('data-disabled')).map((item) => item.textContent)).toEqual(disabled);
  });

  it('offers nothing outside Needs you or without a connected machine', async () => {
    rows(row({ nextStep: 'waiting' }), row({ number: 8, sessions: [{ ...box, reachable: false }] }));
    show();
    expect(await screen.findAllByRole('link', { name: 'Change' })).toHaveLength(2);
    expect(screen.queryByRole('button', { name: /^Actions/ })).not.toBeInTheDocument();
  });

  it('starts with the defaults in the project of a worktree session and links to the result', async () => {
    rows(row());
    show();
    await choose('Fix failing checks');
    expect(screen.queryByLabelText('Project')).not.toBeInTheDocument();
    await start();
    expect(handle).toHaveBeenCalledExactlyOnceWith({ dir: '/code/viewer', remoteId: 'local', repository, type: 'pr', number: 7, mode: 'worktree', action: 'checks', fetchHead: false, platform: 'opencode' });
    expect(await screen.findByText(/Started a session for acme\/viewer#7/)).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'Open session' })).toHaveAttribute('href', '/session/new?platform=opencode');
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(list).toHaveBeenCalledTimes(2);
  });

  it('sends the chosen project, model, effort and instructions', async () => {
    rows(row({ sessions: [session(), session({ sessionId: 's3' }), box] }, false));
    show();
    await choose('Resolve conflicts');
    expect(within(screen.getByLabelText('Project')).getAllByRole('option')).toHaveLength(2);
    await userEvent.selectOptions(screen.getByLabelText('Project'), 'srv/viewer · Box');
    const model = screen.getByRole('combobox', { name: 'Model' });
    await waitFor(() => expect(model).toBeEnabled());
    expect(prepare).toHaveBeenLastCalledWith({ directory: '/srv/viewer', remoteId: 'box', platform: 'r-box:opencode' }, expect.anything());
    await userEvent.click(model);
    await userEvent.click(screen.getByRole('option', { name: /smart/ }));
    await userEvent.click(screen.getByRole('radio', { name: 'high' }));
    await userEvent.click(model);
    await userEvent.type(screen.getByLabelText('Additional instructions'), ' Keep the API. ');
    await start();
    expect(handle).toHaveBeenCalledExactlyOnceWith({ dir: '/srv/viewer', remoteId: 'box', repository, type: 'pr', number: 7, mode: 'worktree', action: 'conflicts', fetchHead: false, model: 'acme/smart', reasoning: 'high', intent: 'Keep the API.' });
  });

  it('asks before fetching a fork', async () => {
    rows(row());
    handle.mockRejectedValueOnce(new upstream.UpstreamApiError({ error: { code: 'requires_fetch', message: 'Fetch?', fetchTarget: 'ocman/pr-7' } }, 409));
    show();
    await choose('Address feedback');
    await start();
    expect(await screen.findByText(/Fetch pull\/7\/head into ocman\/pr-7/)).toBeInTheDocument();
    await userEvent.click(screen.getByRole('button', { name: 'Fetch and start' }));
    expect(handle).toHaveBeenLastCalledWith(expect.objectContaining({ action: 'feedback', fetchHead: true }));
  });

  it('keeps the dialog open through a failure and a refresh, and returns focus', async () => {
    rows(row());
    handle.mockRejectedValueOnce(new Error('This PR is already merged.'));
    prepare.mockRejectedValue(new Error('offline'));
    show();
    await choose('Fix failing checks');
    expect(await screen.findByText(/Some models could not be loaded/)).toBeInTheDocument();
    await start();
    expect(await screen.findByText('This PR is already merged.')).toBeInTheDocument();
    act(() => mocks.updated.forEach((cb) => cb()));
    await waitFor(() => expect(list).toHaveBeenCalledTimes(2));
    expect(screen.getByRole('button', { name: 'Start session' })).toBeEnabled();
    await userEvent.click(screen.getByRole('button', { name: 'Cancel' }));
    expect(screen.getByRole('button', { name: 'Actions for acme/viewer#7' })).toHaveFocus();
  });

  it('reports a session that did not get its prompt', async () => {
    rows(row());
    handle.mockResolvedValue({ ...started, promptError: 'initial prompt was not sent' });
    show();
    await choose('Address feedback');
    await start();
    expect(await screen.findByText(/its first prompt was not sent/)).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'Open session' })).toBeInTheDocument();
  });

  it('waits for capabilities and then loads only the named account catalogs', async () => {
    let resolveCapabilities!: (response: CapabilitiesResponse) => void;
    capabilities.mockReturnValueOnce(new Promise((resolve) => { resolveCapabilities = resolve; }));
    rows(row());
    show();
    await choose('Fix failing checks');
    const model = screen.getByRole('combobox', { name: 'Model' });
    expect(prepare).not.toHaveBeenCalled();
    expect(model).toBeDisabled();
    expect(screen.getByText('Loading models…')).toBeInTheDocument();
    resolveCapabilities({ platforms: [{ id: 'cnx_work', kind: 'opencode', displayName: 'Work', available: true, capabilities: { modelCatalog: true } } as CapabilitiesResponse['platforms'][number]] });
    await waitFor(() => expect(model).toBeEnabled());
    expect(prepare).not.toHaveBeenCalled();
    expect(cached).toHaveBeenCalledExactlyOnceWith({ directory: '/code/viewer', remoteId: 'local', platform: 'cnx_work' }, expect.anything());
    await userEvent.click(model);
    await userEvent.click(screen.getByRole('option', { name: /fast/ }));
    await start();
    expect(handle).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ model: 'cnx_work:acme/fast' }));
    expect(handle.mock.calls[0][0]).not.toHaveProperty('platform');
  });

  it('keeps the default model available when capabilities fail to load', async () => {
    capabilities.mockRejectedValueOnce(new Error('offline'));
    rows(row());
    show();
    await choose('Fix failing checks');
    expect(await screen.findByText(/Some models could not be loaded/)).toBeInTheDocument();
    expect(prepare).not.toHaveBeenCalled();
    await start();
    expect(handle).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ platform: 'opencode' }));
  });
});
