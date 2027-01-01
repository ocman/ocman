// @vitest-environment jsdom
import { act, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { queryClient } from '../../lib/queryClient';
import { ModelPicker } from '../../components/assistant/ModelPicker';
import { useConnectionSelection } from './useConnectionSelection';

type Change = { platform: string; directory?: string; sessionID?: string };
const { machinePlatforms, changes, connects } = vi.hoisted(() => ({
  machinePlatforms: vi.fn(), changes: new Set<(change: Change) => void>(), connects: new Set<() => void>(),
}));
vi.mock('../../lib/useGlobalEvents', () => ({
  onSessionModelsChanged: (cb: (change: Change) => void) => { changes.add(cb); return () => changes.delete(cb); },
  onSseConnect: (cb: () => void) => { connects.add(cb); return () => connects.delete(cb); },
}));
vi.mock('../../lib/useCapabilities', () => ({ useMachinePlatforms: machinePlatforms, useCapabilities: () => undefined }));
const connections = [
  { id: 'cnx_personal', kind: 'codex', name: 'Personal', enabled: true, status: 'ready' },
  { id: 'cnx_work', kind: 'codex', name: 'Work', enabled: true, status: 'ready' },
  { id: 'cnx_disabled', kind: 'codex', name: 'Disabled', enabled: false, status: 'ready' },
  { id: 'cnx_login', kind: 'codex', name: 'Login', enabled: true, status: 'sign-in-required' },
  { id: 'cnx_error', kind: 'codex', name: 'Broken', enabled: true, status: 'error' },
  { id: 'cnx_disabled_error', kind: 'codex', name: 'Disabled Broken', enabled: false, status: 'error' },
  { id: 'cnx_claude', kind: 'claudecode', name: 'Claude', enabled: true, status: 'ready' },
];
const inventory = { supported: true, connections };
const json = (body: unknown) => new Response(JSON.stringify(body), { headers: { 'Content-Type': 'application/json' } });
function Selection({ onModel = vi.fn(), frozen = false, catalog, open = true }: {
  onModel?: (model: string) => void; frozen?: boolean; open?: boolean;
  catalog?: { ready: boolean; error: string; retry: () => void };
}) {
  const { platformForModel, modelPicker } = useConnectionSelection('box', 'r-box:cnx_work', frozen, catalog, { directory: '/repo' });
  return <><output data-testid="route">{platformForModel('codex:openai/model')}</output>
    {open && <ModelPicker open models={[]} modelEntries={[{ platform: 'codex', provider: 'openai', model: 'model' }]}
      context={modelPicker} onSelect={onModel} onClose={vi.fn()} reasoning={{ onSelect: vi.fn() }} />}</>;
}
beforeEach(() => {
  queryClient.clear();
  machinePlatforms.mockReturnValue([{ id: 'r-box:cnx_work', kind: 'codex' }]);
  Element.prototype.scrollIntoView = vi.fn();
});
afterEach(() => { vi.unstubAllGlobals(); queryClient.clear(); });

describe('named platforms in the model picker', () => {
  it('reads the browsed account again only while it is open and its list changed', async () => {
    let model = 'cached';
    const prepare = vi.fn();
    vi.stubGlobal('fetch', vi.fn(async (url: string, init?: RequestInit) => {
      if (url.startsWith('/api/platform-connections')) return json(inventory);
      const request = JSON.parse(String(init?.body));
      prepare(request);
      return json({ platform: request.platform, models: { models: [{ provider: 'p', model }] } });
    }));
    render(<Selection />);
    await userEvent.setup().click(await screen.findByRole('tab', { name: /Claude/ }));
    expect(await screen.findByRole('option', { name: /cached/ })).toBeVisible();
    expect(prepare).toHaveBeenLastCalledWith(expect.objectContaining({ platform: 'r-box:cnx_claude', modelsOnly: true }));
    const announce = (change: Change) => act(() => { for (const cb of changes) cb(change); });

    model = 'changed';
    announce({ platform: 'r-box:cnx_personal', directory: '/repo' });
    announce({ platform: 'r-box:cnx_claude', sessionID: 'ses_1' });
    expect(prepare).toHaveBeenCalledTimes(1);
    announce({ platform: 'r-box:cnx_claude', directory: '/repo' });
    expect(await screen.findByRole('option', { name: /changed/ })).toBeVisible();

    model = 'reconnected';
    act(() => { for (const cb of connects) cb(); });
    expect(await screen.findByRole('option', { name: /reconnected/ })).toBeVisible();
  });

  it.each([/Claude/, 'Favorites'])('reads the %s tab again when it is reopened, since a closed tab misses changes', async (name) => {
    let model = 'before';
    vi.stubGlobal('fetch', vi.fn(async (url: string, init?: RequestInit) => {
      if (url.startsWith('/api/platform-connections')) return json(inventory);
      if (url.startsWith('/api/favorites?')) return json([]);
      const { platform } = JSON.parse(String(init?.body));
      return json({ platform, models: { models: platform === 'r-box:cnx_claude' ? [{ provider: 'p', model, isFavorite: true }] : [] } });
    }));
    render(<Selection />);
    const user = userEvent.setup();
    await user.click(await screen.findByRole('tab', { name }));
    expect(await screen.findByRole('option', { name: /before/ })).toBeVisible();
    await user.click(screen.getByRole('tab', { name: /Work/ }));
    model = 'after';
    act(() => { for (const cb of changes) cb({ platform: 'r-box:cnx_claude', directory: '/repo' }); });
    await user.click(screen.getByRole('tab', { name }));
    expect(await screen.findByRole('option', { name: /after/ })).toBeVisible();
  });

  it('browses favorites on other accounts without changing the draft connection', async () => {
    vi.stubGlobal('fetch', vi.fn(async (url: string, init?: RequestInit) => {
      if (url.startsWith('/api/platform-connections')) return json(inventory);
      if (url.startsWith('/api/favorites?')) return json([{ provider: 'p', model: 'starred' }]);
      expect(url).toBe('/api/sessions/prepare');
      const request = JSON.parse(String(init?.body));
      expect(request).toMatchObject({ directory: '/repo', remoteId: 'box', selectedOnly: true });
      expect(['r-box:cnx_claude', 'r-box:cnx_personal', 'r-box:cnx_work']).toContain(request.platform);
      return json({ platform: request.platform, models: { models: [
        ...(request.platform === 'r-box:cnx_work' ? [] : [{ provider: 'p', model: 'starred' }]), { provider: 'p', model: 'plain' },
      ] } });
    }));
    const onModel = vi.fn();
    render(<Selection onModel={onModel} />);
    const user = userEvent.setup();
    const favorites = await screen.findByRole('tab', { name: 'Favorites' });
    expect(screen.getAllByRole('tab')[0]).toBe(favorites);
    await user.click(favorites);
    await user.click(await screen.findByRole('option', { name: /starred.*Claude/ }));
    expect(await screen.findByRole('option', { name: /starred.*Personal/ })).toBeVisible();
    expect(screen.getAllByRole('option')).toHaveLength(2);
    expect(onModel).toHaveBeenCalledWith('cnx_claude:p/starred');
  });

  it('keeps a sibling favorite selectable with effort when the selected catalog fails', async () => {
    vi.stubGlobal('fetch', vi.fn(async (url: string, init?: RequestInit) => {
      if (url.startsWith('/api/platform-connections')) return json(inventory);
      if (url.startsWith('/api/favorites?')) return json([{ provider: 'p', model: 'starred' }]);
      const { platform } = JSON.parse(String(init?.body));
      if (platform === 'r-box:cnx_work') return new Response('Offline', { status: 503 });
      return json({ platform, models: { models: platform === 'r-box:cnx_personal'
        ? [{ provider: 'p', model: 'starred', reasoning: ['high'] }] : [] } });
    }));
    const onModel = vi.fn();
    const user = userEvent.setup();
    render(<Selection catalog={{ ready: false, error: 'Selected catalog offline', retry: vi.fn() }} onModel={onModel} />);
    expect(await screen.findByText('Selected catalog offline')).toBeVisible();
    await user.click(await screen.findByRole('tab', { name: 'Favorites' }));
    const option = await screen.findByRole('option', { name: /starred.*Personal/ });
    expect(screen.getByText('Some favorites could not be loaded.')).toBeVisible();
    expect(screen.queryByText('Selected catalog offline')).not.toBeInTheDocument();
    await user.click(option);
    expect(screen.getByRole('radio', { name: 'high' })).toBeVisible();
    expect(onModel).not.toHaveBeenCalled();
    await user.click(option);
    expect(onModel).toHaveBeenCalledWith('cnx_personal:p/starred');
  });

  it('retries only the failed favorites source and never lists models returned for the wrong account', async () => {
    let attempts = 0;
    const fetch = vi.fn(async (url: string, init?: RequestInit) => {
      if (url.startsWith('/api/platform-connections')) return json(inventory);
      if (url.startsWith('/api/favorites?')) return json([{ provider: 'p', model: 'starred' }]);
      const { platform } = JSON.parse(String(init?.body));
      if (platform !== 'r-box:cnx_personal') return json({ platform, models: { models: [] } });
      return json({ platform: ++attempts === 1 ? 'r-box:cnx_work' : platform,
        models: { models: [{ provider: 'p', model: 'starred' }] } });
    });
    vi.stubGlobal('fetch', fetch);
    render(<Selection />);
    const user = userEvent.setup();
    await user.click(await screen.findByRole('tab', { name: 'Favorites' }));
    const retry = await screen.findByRole('button', { name: 'Retry' });
    expect(screen.queryByRole('option')).not.toBeInTheDocument();
    const beforeRetry = fetch.mock.calls.length;
    await user.click(retry);
    expect(await screen.findByRole('option', { name: /starred.*Personal/ })).toBeVisible();
    expect(fetch.mock.calls.slice(beforeRetry)).toHaveLength(2);
    expect(attempts).toBe(2);
  });

  it('shows healthy favorites and Retry without waiting for a slow account', async () => {
    let finishSlow!: (response: Response) => void;
    const slow = new Promise<Response>(resolve => { finishSlow = resolve; });
    vi.stubGlobal('fetch', vi.fn(async (url: string, init?: RequestInit) => {
      if (url.startsWith('/api/platform-connections')) return json(inventory);
      if (url.startsWith('/api/favorites?')) return json([{ provider: 'p', model: 'starred' }]);
      const { platform } = JSON.parse(String(init?.body));
      if (platform === 'r-box:cnx_personal') return slow;
      if (platform === 'r-box:cnx_claude') return new Response('Offline', { status: 503 });
      return json({ platform, models: { models: [{ provider: 'p', model: 'starred', reasoning: ['high'] }] } });
    }));
    const user = userEvent.setup();
    const onModel = vi.fn();
    render(<Selection onModel={onModel} />);
    await user.click(await screen.findByRole('tab', { name: 'Favorites' }));
    const work = await screen.findByRole('option', { name: /starred.*Work/ });
    expect(work).toBeVisible();
    expect(screen.getByText('Loading favorites...')).toBeVisible();
    expect(await screen.findByRole('button', { name: 'Retry' })).toBeVisible();
    await user.click(work);
    finishSlow(json({ platform: 'r-box:cnx_personal', models: { models: [{ provider: 'p', model: 'starred' }] } }));
    expect(await screen.findByRole('option', { name: /starred.*Personal/ })).toBeVisible();
    await user.keyboard('{Enter}');
    expect(onModel).toHaveBeenCalledWith('cnx_work:p/starred');
  });

  it('uses named tabs instead of a connection dropdown and disables unavailable accounts', async () => {
    vi.stubGlobal('fetch', vi.fn(async (url: string) => {
      expect(url).toBe('/api/platform-connections?remoteId=box');
      return json(inventory);
    }));
    const onModel = vi.fn();
    const view = render(<Selection onModel={onModel} />);
    expect(await screen.findByRole('tab', { name: 'Work' })).toHaveAttribute('aria-selected', 'true');
    expect(screen.queryByRole('combobox', { name: 'Platform connection' })).not.toBeInTheDocument();
    expect(screen.queryByRole('tab', { name: 'All' })).not.toBeInTheDocument();
    expect(screen.getByTestId('route')).toHaveTextContent('r-box:cnx_work');
    for (const label of ['Disabled (Disabled)', 'Login (Sign-in required)', 'Broken (Check failed)', 'Disabled Broken (Disabled · Check failed)']) {
      expect(screen.getByRole('tab', { name: label })).toBeDisabled();
    }
    await userEvent.setup().click(screen.getByRole('option'));
    expect(onModel).toHaveBeenCalledWith('codex:openai/model');
    view.rerender(<Selection frozen />);
    expect(screen.getByRole('tab', { name: 'Personal' })).toBeDisabled();
  });

  it('browses another account without switching the draft until a model is picked', async () => {
    const fetch = vi.fn(async (url: string, init?: RequestInit) => {
      if (url.startsWith('/api/platform-connections')) return json(inventory);
      const { platform } = JSON.parse(String(init?.body));
      if (platform === 'r-box:cnx_personal') return new Response('Offline', { status: 503 });
      return json({ platform, models: { hasProviders: false, models: [{ platform: 'claudecode', provider: 'anthropic', model: 'sonnet', reasoning: ['high'], isAvailable: false },
        { platform: 'claudecode', provider: 'anthropic', model: 'sonnet-high', hidden: true }] } });
    });
    vi.stubGlobal('fetch', fetch);
    const onModel = vi.fn();
    const user = userEvent.setup();
    const view = render(<Selection onModel={onModel} />);
    await user.click(await screen.findByRole('tab', { name: 'Claude' }));
    expect(screen.getByRole('tab', { name: 'Claude' })).toHaveAttribute('aria-selected', 'true');
    const option = await screen.findByRole('option', { name: /sonnet/ });
    expect(screen.getAllByRole('option')).toHaveLength(1);
    // Without provider data, availability is unknown rather than disconnected.
    expect(screen.queryByText('Disconnected providers')).not.toBeInTheDocument();
    expect(screen.getByTestId('route')).toHaveTextContent('r-box:cnx_work');
    expect(onModel).not.toHaveBeenCalled();
    await user.click(option);
    await user.click(option);
    expect(onModel).toHaveBeenCalledExactlyOnceWith('cnx_claude:anthropic/sonnet');

    await user.click(screen.getByRole('tab', { name: 'Personal' }));
    expect(await screen.findByText('Could not load models for Personal.')).toBeVisible();
    expect(screen.queryByRole('option')).not.toBeInTheDocument();

    // Closing the picker forgets the browsed account.
    view.rerender(<Selection onModel={onModel} open={false} />);
    view.rerender(<Selection onModel={onModel} />);
    expect(await screen.findByRole('tab', { name: 'Work' })).toHaveAttribute('aria-selected', 'true');
    expect(screen.getByRole('option', { name: /model/ })).toBeVisible();
  });

  it('drops a browsed sibling view as soon as the draft freezes', async () => {
    vi.stubGlobal('fetch', vi.fn(async (url: string, init?: RequestInit) => {
      if (url.startsWith('/api/platform-connections')) return json(inventory);
      const { platform } = JSON.parse(String(init?.body));
      return json({ platform, models: { hasProviders: true, models: [{ platform: 'claudecode', provider: 'anthropic', model: 'sonnet', reasoning: ['high'] }] } });
    }));
    const onModel = vi.fn();
    const view = render(<Selection onModel={onModel} />);
    await userEvent.setup().click(await screen.findByRole('tab', { name: 'Claude' }));
    expect(await screen.findByRole('option', { name: /sonnet/ })).toBeVisible();
    view.rerender(<Selection onModel={onModel} frozen />);
    expect(screen.getByRole('tab', { name: 'Work' })).toHaveAttribute('aria-selected', 'true');
    expect(screen.queryByRole('option', { name: /sonnet/ })).not.toBeInTheDocument();
    expect(screen.getByRole('option', { name: /model/ })).toBeVisible();
    expect(screen.queryByRole('radio', { name: 'high' })).not.toBeInTheDocument();
  });

  it('offers retry on inventory failure without replacing the selected account with a sibling', async () => {
    const fetch = vi.fn().mockResolvedValueOnce(new Response('Owner unavailable', { status: 503 })).mockResolvedValue(json(inventory));
    vi.stubGlobal('fetch', fetch);
    render(<Selection />);
    expect(await screen.findByText(/Could not load platform connections/)).toBeVisible();
    await userEvent.setup().click(screen.getByRole('button', { name: 'Retry' }));
    expect(await screen.findByRole('tab', { name: 'Work' })).toHaveAttribute('aria-selected', 'true');
    expect(fetch).toHaveBeenCalledTimes(2);
  });

  it('keeps legacy model tabs when the owner reports unsupported', async () => {
    const fetch = vi.fn(async () => json({ supported: false, connections: [] }));
    vi.stubGlobal('fetch', fetch);
    render(<Selection />);
    await waitFor(() => expect(queryClient.getQueryData(['platform-connections', 'box'])).toEqual({ supported: false, connections: [] }));
    expect(screen.queryByRole('tablist')).not.toBeInTheDocument();
  });

});
