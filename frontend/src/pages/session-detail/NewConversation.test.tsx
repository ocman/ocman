// @vitest-environment jsdom
import { act, render, renderHook, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import type { ComposerProps } from '../../components/assistant/composerTypes';
import { clearDraft, getDraft, resetDraftTextsForTests, saveDraft } from '../../lib/composerDraft';
import { clearFailedSends } from '../../test/failedSends';
import { useFirstSubmission } from './firstSubmission';
import { clearSettingsCache } from '../../lib/projectSettingsCache';
import { ModelPicker } from '../../components/assistant/ModelPicker';
import { useComposerModel } from './useComposerModel';
import type { Message } from '../../lib/api';
import type { SessionMetadata } from '../../lib/sessionReducer';
import { getConversationDraft, rememberConversationDraft, useNewConversationDrafts } from '../../lib/newConversationDrafts';
import { transact } from '../../lib/draftDb';
import { queryClient } from '../../lib/queryClient';

const mocks = vi.hoisted(() => ({
  prepare: vi.fn(), cachedModels: vi.fn(async () => { throw new Error('nothing cached'); }), start: vi.fn(), info: vi.fn(), worktrees: vi.fn(), baseRef: vi.fn(), post: vi.fn(), seed: vi.fn(),
  openWorktreeForm: vi.fn(), addFavorite: vi.fn(), removeFavorite: vi.fn(), settings: vi.fn(), caps: { shellExec: true },
  progress: new Set<(id: string, step: string, state: string) => void>(),
  namedPlatforms: false, showModelPicker: false,
}));
vi.mock('../../lib/useGlobalEvents', () => ({
  onSessionModelsChanged: () => () => {}, onSseConnect: () => () => {},
  onSessionStartProgress: (cb: (id: string, step: string, state: string) => void) => {
    mocks.progress.add(cb);
    return () => mocks.progress.delete(cb);
  },
}));
vi.mock('../../lib/api', () => ({
  api: { prepareSession: mocks.prepare, cachedModels: mocks.cachedModels, startSession: mocks.start, addFavorite: mocks.addFavorite, removeFavorite: mocks.removeFavorite },
  fetchJSON: (url: string, signal?: AbortSignal) => url.startsWith('/api/project/settings') ? mocks.settings(url) : url.startsWith('/api/worktree/list') ? mocks.worktrees(url, signal) : url.startsWith('/api/worktree/default-base-ref') ? mocks.baseRef(url, signal) : mocks.info(url, signal),
  postJSON: mocks.post,
}));
vi.mock('../../lib/apiStore', () => ({
  useApiStore: Object.assign((selector: (s: Record<string, unknown>) => unknown) => selector({ seedNewSession: mocks.seed }), {
    getState: () => ({ seedNewSession: mocks.seed, getCachedSession: () => null, recentSessions: [] }),
  }),
}));
vi.mock('../../lib/uiStore', () => ({
  useUiStore: Object.assign((selector: (s: Record<string, unknown>) => unknown) => selector({ openWorktreeForm: mocks.openWorktreeForm }), {
    getState: () => ({ lastOpenedSessionId: undefined }),
  }),
}));
vi.mock('../../lib/useCapabilities', () => ({
  useCapabilities: () => ({ platforms: [{ id: 'r-machine:opencode', displayName: 'OpenCode' }] }),
  useWorktreeLaunch: () => true,
  usePlatformCapabilities: () => mocks.caps,
  useMachinePlatforms: (remoteId: string) => mocks.namedPlatforms ? [{ id: 'r-machine:cnx_work', kind: 'codex' }] : ['opencode', 'claudecode'].map((base) => ({ id: remoteId === 'local' ? base : `r-${remoteId}:${base}` })),
}));
vi.mock('../../lib/remoteLog', () => ({ remoteLog: { error: vi.fn(), warn: vi.fn() } }));
let composer: ComposerProps;
vi.mock('../../components/assistant/Composer', () => ({
  Composer: (props: ComposerProps) => {
    composer = props;
    return mocks.showModelPicker ? <ModelPicker open models={props.models ?? []} modelEntries={props.modelEntries}
      context={props.modelPicker} onSelect={props.onModelChange!} onClose={vi.fn()} /> : <span>{props.target}:{String(props.disabled)}</span>;
  },
}));
import { NewConversation } from './NewConversation';
import { startHandoffs, startModels } from './startHandoffs';

const navigate = vi.fn();
const navigateToSession = vi.fn();
function mount(params = { directory: '/repo', remoteId: 'machine', platform: 'r-machine:opencode' } as Record<string, string | undefined>) {
  return render(<NewConversation params={{ directory: params.directory!, remoteId: params.remoteId, platform: params.platform, title: params.title, draftId: params.draftId || 'new' }}
    composerRef={null} navigate={navigate} navigateToSession={navigateToSession} />);
}
const ready = () => waitFor(() => {
  expect(composer.agentsLoaded).toBe(true);
  expect(composer.worktrees).toBeDefined();
});

describe('NewConversation', () => {
  beforeEach(() => {
    vi.resetAllMocks();
    mocks.namedPlatforms = false;
    mocks.showModelPicker = false;
    startModels.clear();
    window.localStorage.clear();
    resetDraftTextsForTests();
    useNewConversationDrafts.setState({ drafts: [], starts: {} });
    clearSettingsCache();
    mocks.settings.mockResolvedValue({ models: [], off: false, defaultAgent: 'build' });
    mocks.progress.clear();
    clearDraft('new');
    clearDraft('child');
    clearFailedSends('s2');
    useFirstSubmission.setState({ entries: {} });
    window.localStorage.removeItem('ocman.projectModels.v1');
    mocks.prepare.mockResolvedValue({
      platform: 'r-machine:opencode', liveConnection: true, defaultAgent: 'plan', defaultModel: 'prov/default',
      agents: [{ name: 'build' }, { name: 'plan', model: 'prov/plan-model' }], commands: [{ name: 'review', description: 'Review', source: 'command' }],
      models: { hasProviders: true, models: [{ provider: 'prov', model: 'big' }] },
    });
    mocks.info.mockResolvedValue({ '/repo': { branch: 'main' } });
    mocks.baseRef.mockResolvedValue({ baseRef: 'main' });
    mocks.worktrees.mockResolvedValue({ worktrees: [{ path: '/repo', branch: 'main', main: true }] });
    mocks.start.mockResolvedValue({ sessionId: 'child', platform: 'r-machine:opencode', remoteId: 'machine', directory: '/worktrees/fix', firstMessageSent: true, firstMessageError: '' });
  });

  it.each([
    ['unadvertised level', 'prov/big', { provider: 'prov', model: 'big', reasoning: ['low'] }, undefined],
    ['model without levels', 'prov/big', { provider: 'prov', model: 'big' }, undefined],
    ['named account', 'cnx_work:openai/big', { platform: 'codex', provider: 'openai', model: 'big', reasoning: ['high'] }, 'high'],
    ['named account without the level', 'cnx_work:openai/big', { platform: 'codex', provider: 'openai', model: 'big', reasoning: ['low'] }, undefined],
  ])('inherits the project effort only when the prepared model advertises it: %s', async (_name, model, entry, reasoning) => {
    const platform = model.startsWith('cnx_') ? 'r-machine:cnx_work' : 'r-machine:opencode';
    mocks.settings.mockResolvedValue({ models: [], off: false, defaultAgent: 'build', defaults: { model, reasoning: 'high', agent: '', worktree: '' } });
    mocks.prepare.mockResolvedValue({ platform, agents: [], commands: [], models: { hasProviders: true, models: [entry] } });
    mount({ directory: '/repo', remoteId: 'machine', platform });
    await ready();
    expect(composer.selectedReasoning).toBe(reasoning ?? '');
    await act(() => composer.onSend!('Fix login'));
    expect(mocks.start).toHaveBeenCalledWith(expect.objectContaining({ send: expect.objectContaining({ model, reasoning }) }));
  });

  it.each([
    ['the project default', () => {}, 'prov/big', 'high'],
    ['an explicit effort', () => composer.onReasoningChange!('low'), 'prov/big', 'low'],
    ['an explicit platform default', () => composer.onReasoningChange!(''), 'prov/big', undefined],
    ['another model', () => composer.onModelChange!('prov/other'), 'prov/other', undefined],
    ['another model and effort together', () => { composer.onModelChange!('prov/other'); composer.onReasoningChange!('low'); }, 'prov/other', 'low'],
  ])('starts with the project reasoning effort unless overridden: %s', async (_name, choose, model, reasoning) => {
    mocks.settings.mockResolvedValue({ models: [], off: false, defaultAgent: 'build', defaults: { model: 'prov/big', reasoning: 'high', agent: '', worktree: '' } });
    mocks.prepare.mockResolvedValue({ platform: 'r-machine:opencode', agents: [], commands: [], models: { hasProviders: true, models: [{ provider: 'prov', model: 'big', reasoning: ['low', 'high'] }] } });
    mount();
    await ready();
    expect(composer.selectedReasoning).toBe('high');
    act(choose);
    expect(composer.selectedReasoning).toBe(reasoning ?? '');
    await act(() => composer.onSend!('Fix login'));
    expect(mocks.start).toHaveBeenCalledWith(expect.objectContaining({ send: expect.objectContaining({ model, reasoning }) }));
  });

  it('routes a cross-platform model pick to the sole matching named connection', async () => {
    mocks.namedPlatforms = true;
    queryClient.clear();
    const connections = [
      { id: 'cnx_work', kind: 'codex', name: 'Work', enabled: true, status: 'ready' },
      { id: 'cnx_claude', kind: 'claudecode', name: 'Claude', enabled: true, status: 'ready' },
    ];
    vi.stubGlobal('fetch', vi.fn(async () => new Response(JSON.stringify({ supported: true, connections }), { headers: { 'Content-Type': 'application/json' } })));
    mocks.prepare.mockResolvedValue({ platform: 'r-machine:cnx_work', agents: [], commands: [],
      defaultModel: 'codex:openai/model', models: { hasProviders: true, models: [
        { platform: 'codex', provider: 'openai', model: 'model', isFavorite: true },
        { platform: 'claudecode', provider: 'anthropic', model: 'sonnet', isFavorite: true },
      ] } });
    const view = mount({ directory: '/repo', remoteId: 'machine', platform: 'r-machine:cnx_work' });
    try {
      await ready();
      await waitFor(() => expect(composer.modelPicker?.tabs).toBeDefined());
      expect(composer.modelEntries?.filter(m => m.isFavorite).map(m => m.model)).toEqual(['model']);
      act(() => composer.onModelChange!('claudecode:anthropic/sonnet'));
      expect(screen.queryByText('Choose a connection for this model before changing platforms.')).not.toBeInTheDocument();
      expect(navigate).toHaveBeenLastCalledWith(expect.stringContaining('platform=r-machine%3Acnx_claude'));
      expect(composer.selectedModel).toBe('claudecode:anthropic/sonnet');
      await act(() => composer.onSend!('Use Claude'));
      expect(mocks.start).toHaveBeenCalledWith(expect.objectContaining({ platform: 'r-machine:cnx_claude',
        send: expect.objectContaining({ model: 'claudecode:anthropic/sonnet' }) }));
    } finally {
      view.unmount();
      vi.unstubAllGlobals();
      queryClient.clear();
    }
  });

  it('submits on the account of a model picked while browsing it, after a favorite bound to the previous account', async () => {
    mocks.namedPlatforms = true;
    queryClient.clear();
    const accounts = ['work', 'personal'].map(name => ({ id: `cnx_${name}`, kind: 'codex', name, enabled: true, status: 'ready' }));
    vi.stubGlobal('fetch', vi.fn(async () => Response.json({ supported: true, connections: accounts })));
    const props = { directory: '/repo', remoteId: 'machine', draftId: 'new' };
    mocks.prepare.mockImplementation(async ({ platform }) => ({ platform, agents: [], commands: [],
      defaultModel: 'codex:openai/default', models: { hasProviders: true, models: [{ platform: 'codex', provider: 'openai', model: 'default' }] } }));
    const view = mount({ ...props, platform: 'r-machine:cnx_work' });
    try {
      await ready();
      await waitFor(() => expect(composer.modelPicker?.tabs?.value).toBe('r-machine:cnx_work'));
      act(() => {
        composer.onModelChange!('cnx_work:openai/starred');
        composer.onReasoningChange!('high');
      });
      act(() => composer.modelPicker!.tabs!.onChange('r-machine:cnx_personal'));
      expect(composer.modelPicker?.tabs?.value).toBe('r-machine:cnx_personal');
      expect(navigate).not.toHaveBeenCalled();
      act(() => composer.onModelChange!('cnx_personal:openai/default'));
      expect(navigate).toHaveBeenLastCalledWith(expect.stringContaining('platform=r-machine%3Acnx_personal'));
      view.rerender(<NewConversation params={{ ...props, platform: 'r-machine:cnx_personal' }} composerRef={null} navigate={navigate} navigateToSession={navigateToSession} />);
      await waitFor(() => expect(composer.modelPicker?.tabs?.value).toBe('r-machine:cnx_personal'));
      await ready();
      await act(() => composer.onSend!('Use the personal account'));
      expect(mocks.start).toHaveBeenCalledWith(expect.objectContaining({ platform: 'r-machine:cnx_personal',
        send: expect.objectContaining({ model: 'cnx_personal:openai/default', reasoning: undefined }) }));
    } finally {
      view.unmount();
      vi.unstubAllGlobals();
      queryClient.clear();
    }
  });

  it('refreshes only the starred account, so a sibling star never re-prepares the draft account', async () => {
    mocks.namedPlatforms = true;
    queryClient.clear();
    const accounts = ['work', 'personal'].map(name => ({ id: `cnx_${name}`, kind: 'codex', name, enabled: true, status: 'ready' }));
    vi.stubGlobal('fetch', vi.fn(async () => Response.json({ supported: true, connections: accounts })));
    mocks.prepare.mockImplementation(async ({ platform }) => ({ platform, agents: [], commands: [], additionalModels: false,
      models: { hasProviders: true, models: [{ platform: 'codex', provider: 'openai', model: 'default' }] } }));
    mocks.addFavorite.mockResolvedValue(undefined);
    const view = mount({ directory: '/repo', remoteId: 'machine', platform: 'r-machine:cnx_work' });
    try {
      await ready();
      await waitFor(() => expect(composer.modelPicker?.tabs?.value).toBe('r-machine:cnx_work'));
      const prepared = mocks.prepare.mock.calls.length;
      await act(() => composer.onToggleFavorite!('openai', 'default', true, 'cnx_personal'));
      expect(mocks.addFavorite).toHaveBeenLastCalledWith('r-machine:cnx_personal', 'openai', 'default');
      expect(mocks.prepare).toHaveBeenCalledTimes(prepared);
      await act(() => composer.onToggleFavorite!('openai', 'default', true, 'cnx_work'));
      expect(mocks.addFavorite).toHaveBeenLastCalledWith('r-machine:cnx_work', 'openai', 'default');
      await waitFor(() => expect(mocks.prepare.mock.calls.length).toBeGreaterThan(prepared));
    } finally {
      view.unmount();
      vi.unstubAllGlobals();
      queryClient.clear();
    }
  });

  it.each([
    { account: 'cnx_work', discoveryPending: false },
    { account: 'cnx_work', discoveryPending: true },
    { account: 'cnx_personal', discoveryPending: false },
  ])('restores a remembered account model in a fresh draft ($account, discovery pending: $discoveryPending)', async ({ account, discoveryPending }) => {
    mocks.namedPlatforms = true;
    queryClient.clear();
    const accounts = ['work', 'personal'].map(name => ({ id: `cnx_${name}`, kind: 'codex', name, enabled: true, status: 'ready' }));
    vi.stubGlobal('fetch', vi.fn(async () => Response.json({ supported: true, connections: accounts })));
    mocks.prepare.mockImplementation(async ({ platform }) => ({ platform, agents: [], commands: [], additionalModels: false,
      defaultModel: 'codex:openai/default', models: { hasProviders: true, models: [
        { platform: 'codex', provider: 'openai', model: 'default' }, { platform: 'codex', provider: 'openai', model: 'manual' },
      ] } }));
    const first = mount({ directory: '/repo', remoteId: 'machine', platform: 'r-machine:cnx_work' });
    try {
      await ready();
      await waitFor(() => expect(composer.modelPicker?.tabs?.value).toBe('r-machine:cnx_work'));
      act(() => composer.onModelChange!('cnx_work:openai/manual'));
      first.unmount();
      if (discoveryPending) {
        // The fresh draft has its prepared catalog before capabilities arrive.
        mocks.namedPlatforms = false;
        queryClient.clear();
      }

      const platform = `r-machine:${account}`;
      const fresh = mount({ directory: '/repo', remoteId: 'machine', platform, draftId: 'fresh-draft' });
      try {
        await ready();
        await act(() => composer.onSend!('Use the remembered model if it belongs to this account'));
        expect(mocks.start).toHaveBeenCalledWith(expect.objectContaining({ platform,
          send: expect.objectContaining({ model: account === 'cnx_work' ? 'cnx_work:openai/manual' : 'codex:openai/default' }) }));
      } finally {
        fresh.unmount();
      }
    } finally {
      first.unmount();
      vi.unstubAllGlobals();
      queryClient.clear();
    }
  });

  it.each([undefined, 'r-machine:cnx_work'])('uses the exact favorite route and respects a restored account (%s)', async (initial) => {
    mocks.namedPlatforms = true;
    queryClient.clear();
    const accounts = ['work', 'personal'].map(name => ({ id: `cnx_${name}`, kind: 'codex', name, enabled: true, status: 'ready' }));
    vi.stubGlobal('fetch', vi.fn(async () => Response.json({ supported: true, connections: accounts })));
    const props = { directory: '/repo', remoteId: 'machine', draftId: 'new' };
    mocks.prepare.mockImplementation(async ({ platform }) => {
      if (!platform) throw new Error('Implicit account offline');
      return { platform, agents: [], commands: [], defaultModel: 'codex:openai/default',
        models: { hasProviders: true, models: [{ platform: 'codex', provider: 'openai', model: 'starred', reasoning: ['high'] }] } };
    });
    const view = mount({ ...props, platform: initial });
    const route = (platform: string) => view.rerender(<NewConversation params={{ ...props, platform }} composerRef={null} navigate={navigate} navigateToSession={navigateToSession} />);
    try {
      if (initial) await ready();
      else expect(await screen.findByText('Implicit account offline')).toBeVisible();
      await waitFor(() => expect(composer.modelPicker?.tabs).toBeDefined());
      act(() => {
        composer.onModelChange!('cnx_personal:openai/starred');
        composer.onReasoningChange!('high');
      });
      expect(navigate).toHaveBeenLastCalledWith(expect.stringContaining('platform=r-machine%3Acnx_personal'));
      route('r-machine:cnx_personal');
      await ready();
      expect(composer.selectedReasoning).toBe('high');
      expect(composer.modelEntries).toEqual(expect.arrayContaining([expect.objectContaining({ platform: 'cnx_personal', model: 'starred', reasoning: ['high'] })]));
      if (initial) { route(initial); await ready(); }
      await act(() => composer.onSend!('Use the active account'));
      expect(mocks.start).toHaveBeenCalledWith(expect.objectContaining({ platform: initial || 'r-machine:cnx_personal',
        send: expect.objectContaining({ reasoning: initial ? undefined : 'high' }) }));
    } finally {
      view.unmount();
      vi.unstubAllGlobals();
      queryClient.clear();
    }
  });

  it.each([false, true])('applies a chosen permission mode at creation, else keeps defaults (chosen=%s)', async (chosen) => {
    mocks.caps = { shellExec: true, permissionRules: true } as typeof mocks.caps;
    try {
      mount();
      await ready();
      type Control = React.ReactElement<{ value: string; onChange: (id: string) => void }>;
      expect((composer.permissionControl as Control).props.value).toBe('default');
      if (chosen) {
        act(() => (composer.permissionControl as Control).props.onChange('plan'));
        expect(getConversationDraft('new')?.permissionMode).toBe('plan');
      }
      await act(() => composer.onSend!('First'));
      const request = mocks.start.mock.calls[0][0];
      if (chosen) {
        expect(request.permissionRules).toEqual([{ permission: 'edit', pattern: '*', action: 'deny' }, { permission: 'bash', pattern: '*', action: 'deny' }]);
      } else {
        expect(request).not.toHaveProperty('permissionRules');
      }
    } finally {
      mocks.caps = { shellExec: true };
    }
  });

  it('resets owner selections and clone target without remounting on a machine change', async () => {
    const view = mount();
    await ready();
    act(() => {
      composer.onModelChange!('prov/manual');
      composer.onAgentChange!('build');
      composer.onReasoningChange!('high');
      composer.onTargetChange!('dir:/repo/old-worktree');
    });
    const original = view.container.querySelector('span');
    await act(() => composer.onMachineChange!({ dir: '/clone', remoteId: 'box', remoteName: 'Box', platform: 'r-box:opencode', cloneUrl: 'https://example.com/repo.git' }));
    mocks.prepare.mockReturnValue(new Promise(() => {}));
    view.rerender(<NewConversation params={{ directory: '/clone', remoteId: 'box', platform: 'r-box:opencode', draftId: 'new' }}
      composerRef={null} navigate={navigate} navigateToSession={navigateToSession} />);
    expect(view.container.querySelector('span')).toBe(original);
    expect(composer.selectedAgent).toBe('');
    expect(composer.selectedReasoning).toBe('');
    expect(composer.selectedModel).not.toBe('prov/manual');
    expect(composer.agentsLoaded).toBe(false);
    expect(composer.target).toBe('current');
    expect(composer.machineSource).toEqual({ directory: '/repo', remoteId: 'machine' });
    expect(screen.getByRole('status')).toHaveTextContent('clone https://example.com/repo.git');
    expect(mocks.prepare).toHaveBeenLastCalledWith({ directory: '/clone', remoteId: 'box', platform: 'r-box:opencode', selectedOnly: true, pendingClone: true }, expect.any(AbortSignal));
  });

  it('keeps base lookup failures retryable instead of assuming worktrees are available', async () => {
    mocks.baseRef.mockRejectedValueOnce(new Error('base lookup offline'));
    mount();
    expect(await screen.findByRole('alert')).toHaveTextContent('base lookup offline');
    expect(composer.worktreesSupported).toBe(false);
    await act(async () => screen.getByRole('button', { name: 'Retry' }).click());
    await ready();
    expect(composer.worktreesSupported).toBe(true);
  });

  it('does not reuse another machine or directory catalog', async () => {
    const first = mount();
    await ready();
    first.unmount();
    mocks.prepare.mockReturnValue(new Promise(() => {}));
    const otherMachine = mount({ directory: '/repo', remoteId: 'other' });
    expect(composer.agentsLoaded).toBe(false);
    expect(composer.models).not.toContain('prov/big');
    otherMachine.unmount();
    mount({ directory: '/other', remoteId: 'machine', platform: 'r-machine:opencode' });
    expect(composer.agentsLoaded).toBe(false);
  });

  it('keeps cached choices visible on refresh failure but waits for fresh preparation before sending', async () => {
    const first = mount();
    await ready();
    first.unmount();
    let fail!: (error: Error) => void;
    mocks.prepare.mockReturnValueOnce(new Promise((_resolve, reject) => { fail = reject; }));
    mount();
    let submission!: Promise<void>;
    act(() => { submission = composer.onSend!('hello') as Promise<void>; });
    expect(mocks.start).not.toHaveBeenCalled();
    const rejected = expect(submission).rejects.toThrow('offline');
    await act(async () => { fail(new Error('offline')); });
    await rejected;
    expect(composer.agentsLoaded).toBe(true);
    expect(composer.models).toContain('prov/big');
    expect(mocks.start).not.toHaveBeenCalled();
  });

  it('submits the current checkout when a restored worktree is no longer available', async () => {
    rememberConversationDraft({ draftId: 'first', directory: '/repo', target: 'dir:/old/worktree' });
    mount({ directory: '/repo', draftId: 'first' });
    await ready();
    expect(composer.target).toBe('current');
    await act(async () => { await composer.onSend!('run here'); });
    expect(mocks.start).toHaveBeenCalledWith(expect.objectContaining({ directory: '/repo', worktree: false }));
  });

  it('rejects a machine change when a pending draft is reopened', async () => {
    mocks.start.mockReturnValue(new Promise(() => {}));
    const first = mount({ directory: '/repo', draftId: 'pending' });
    await ready();
    act(() => { void composer.onSend!('start once'); });
    await waitFor(() => expect(mocks.start).toHaveBeenCalledTimes(1));
    first.unmount();
    mount({ directory: '/repo', draftId: 'pending' });
    await ready();
    await expect(composer.onMachineChange!({ dir: '/repo', remoteId: 'box', remoteName: 'Box', platform: 'r-box:opencode' }))
      .rejects.toThrow('already in progress');
    expect(navigate).not.toHaveBeenCalled();
  });

  it('refreshes the owner catalog after changing favorites and preserves manual model selection', async () => {
    mount();
    await waitFor(() => expect(composer.agentsLoaded).toBe(true));
    act(() => composer.onModelChange!('prov/manual'));
    expect(composer.selectedModel).toBe('prov/manual');
    await act(async () => { await composer.onToggleFavorite!('prov', 'manual', true); });
    expect(mocks.addFavorite).toHaveBeenCalledWith('r-machine:opencode', 'prov', 'manual');
    await waitFor(() => expect(composer.agentsLoaded).toBe(true));
    expect(composer.selectedModel).toBe('prov/manual');
    await act(async () => { await composer.onToggleFavorite!('prov', 'manual', false); });
    expect(mocks.removeFavorite).toHaveBeenCalledWith('r-machine:opencode', 'prov', 'manual');
    mocks.addFavorite.mockRejectedValueOnce(new Error('offline'));
    const calls = mocks.prepare.mock.calls.length;
    await act(async () => { await composer.onToggleFavorite!('prov', 'manual', true); });
    expect(mocks.prepare).toHaveBeenCalledTimes(calls);
    act(() => composer.onRefreshModels!());
    await waitFor(() => expect(mocks.prepare).toHaveBeenCalledTimes(calls + 1));
  });

  it('keeps a failed custom command as child-keyed retry state', async () => {
    mocks.post.mockRejectedValueOnce(new Error('command offline'));
    mount();
    await ready();
    await act(() => composer.onCommand!('review', 'main'));
    await waitFor(() => expect(useFirstSubmission.getState().entries.child).toMatchObject({ text: '/review main', error: 'command offline' }));
    expect(navigate).toHaveBeenCalledWith('/session/child', { replace: true });
  });

  it('creates the session at the target with the first prompt and moves there', async () => {
    mount({ directory: '/repo', remoteId: 'machine', platform: 'r-machine:opencode', title: 'Login' });
    await ready();
    await waitFor(() => expect(composer.agentsLoaded).toBe(true));
    act(() => composer.onAgentChange!('plan'));
    expect(composer.selectedModel).toBe('prov/plan-model');
    const images = [{ url: 'data:image/png;base64,abc', mime: 'image/png' }];
    saveDraft('new', 'Fix login');
    await act(() => composer.onSend!('Fix login', images));
    expect(mocks.start).toHaveBeenCalledWith({
      directory: '/repo', remoteId: 'machine', platform: 'r-machine:opencode', title: 'Login', prompt: 'Fix login', worktree: true, startId: expect.any(String),
      send: { message: 'Fix login', images, model: 'prov/plan-model', agent: 'plan', reasoning: undefined },
    });
    expect(mocks.seed).toHaveBeenCalledWith('child', '/worktrees/fix', 'r-machine:opencode', 'Login', 'machine');
    expect(startModels.get('child')).toBe('prov/plan-model');
    expect(JSON.parse(localStorage.getItem('ocman.sessionModels.v1') || '{}').child).toBe('prov/plan-model');
    expect(navigate).toHaveBeenCalledWith('/session/child', { replace: true });
    // The shared new-conversation draft now belongs to the session.
    expect(getDraft('new')).toBe('');
    expect(getDraft('child')).toBe('');
  });

  it('keeps the chosen model for follow-ups before the first response arrives', async () => {
    mount();
    await ready();
    act(() => composer.onModelChange!('prov/manual'));
    await act(() => composer.onSend!('First prompt'));
    expect(mocks.start).toHaveBeenCalledWith(expect.objectContaining({
      send: expect.objectContaining({ model: 'prov/manual' }),
    }));

    const setSelectedModel = vi.fn();
    const options = {
      id: 'child',
      session: { id: 'child', directory: '/worktrees/fix', defaultModel: 'prov/default', projectDefaultModel: 'prov/project' } as SessionMetadata,
      messages: [] as Message[], parts: [], modelOptions: [], agents: [],
      setSelectedModel, setSelectedAgent: vi.fn(), setSelectedReasoning: vi.fn(),
    };
    const { rerender } = renderHook(useComposerModel, { initialProps: options });
    expect(setSelectedModel).toHaveBeenLastCalledWith('prov/manual');
    expect(startModels.has('child')).toBe(false);
    rerender({ ...options, messages: [{
      id: 'first', sessionId: 'child', timeCreated: 1,
      data: { role: 'user', model: { providerID: 'prov', modelID: 'manual' } },
    } as Message] });
    expect(setSelectedModel).toHaveBeenCalledTimes(1);
    expect(setSelectedModel).toHaveBeenLastCalledWith('prov/manual');
  });

  it('starts in an existing worktree selected from the owner’s list', async () => {
    mocks.worktrees.mockResolvedValue({ worktrees: [
      { path: '/repo', branch: 'main', main: true },
      { path: '/feature', branch: 'feature', main: false },
    ] });
    mount();
    await ready();
    expect(composer.worktrees).toEqual([{ path: '/feature', branch: 'feature' }]);
    act(() => composer.onTargetChange!('dir:/feature'));
    await act(() => composer.onSend!('Fix login'));
    expect(mocks.start).toHaveBeenCalledWith(expect.objectContaining({ directory: '/feature', worktree: false }));
  });

  it('cannot start in a worktree from a linked worktree or a non-repository', async () => {
    mocks.prepare.mockResolvedValue({ platform: 'opencode', agents: [], commands: [], models: { models: [] }, liveConnection: true });
    mocks.worktrees.mockResolvedValue({ worktrees: [{ path: '/repo', branch: 'main', main: true }, { path: '/wt/feat', branch: 'feat' }] });
    mount({ directory: '/wt/feat/sub', remoteId: 'local', platform: undefined });
    await ready();
    expect(composer.worktreesSupported).toBe(false);
    expect(composer.target).toBe('current');
    await act(() => composer.onSend!('hi'));
    expect(mocks.start).toHaveBeenCalledWith(expect.objectContaining({ worktree: false, platform: 'opencode' }));
  });

  it('starts without crypto.randomUUID (plain-HTTP, non-secure context)', async () => {
    vi.stubGlobal('crypto', { getRandomValues: (values: Uint32Array) => values.fill(1) });
    try {
      mount();
      await ready();
      await act(() => composer.onSend!('Fix login'));
      expect(mocks.start).toHaveBeenCalledWith(expect.objectContaining({ startId: '00000001'.repeat(4) }));
      expect(navigate).toHaveBeenCalledWith('/session/child', { replace: true });
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it('keeps a newer start’s prompt when an older start fails afterwards', async () => {
    let failOld!: (err: Error) => void;
    mocks.start.mockReturnValueOnce(new Promise((_, reject) => { failOld = reject; }));
    mocks.start.mockReturnValueOnce(new Promise(() => {}));
    const view = mount({ directory: '/repo', remoteId: 'machine', platform: 'r-machine:opencode', title: 'A' });
    await ready();
    let old!: Promise<void>;
    act(() => { old = Promise.resolve(composer.onSend!('first')).catch(() => {}); });
    await waitFor(() => expect(mocks.start).toHaveBeenCalledTimes(1));
    // Open an independent draft on the same mounted page, then start again.
    view.rerender(<NewConversation params={{ directory: '/repo', remoteId: 'machine', platform: 'r-machine:opencode', title: 'B', draftId: 'second' }}
      composerRef={null} navigate={navigate} navigateToSession={navigateToSession} />);
    await ready();
    act(() => { void Promise.resolve(composer.onSend!('second')).catch(() => {}); });
    await waitFor(() => expect(mocks.start).toHaveBeenCalledTimes(2));
    expect(screen.getByTestId('pending-prompt')).toHaveTextContent('second');
    await act(async () => { failOld(new Error('old failed')); await old; });
    expect(screen.getByTestId('pending-prompt')).toHaveTextContent('second');
  });

  it('shows the prompt as the first message with the server-reported steps until the session exists', async () => {
    let finish!: (value: unknown) => void;
    mocks.start.mockReturnValueOnce(new Promise((resolve) => { finish = resolve; }));
    mount();
    await ready();
    let sent!: Promise<void>;
    act(() => { sent = Promise.resolve(composer.onSend!('Fix login')); });
    expect(screen.getByTestId('pending-prompt')).toHaveTextContent('Fix login');
    expect(screen.getByTestId('start-progress')).toHaveTextContent('Starting session');
    await waitFor(() => expect(mocks.start).toHaveBeenCalled());
    const { startId } = mocks.start.mock.calls[0][0];
    act(() => {
      for (const cb of mocks.progress) {
        cb('someone-else', 'session', 'active');
        cb(startId, 'platform', 'active');
        cb(startId, 'worktree', 'active');
        cb(startId, 'worktree', 'done');
      }
    });
    // Parallel steps render together, in a fixed order.
    expect(screen.getByTestId('start-step-platform')).toHaveTextContent('Launching OpenCode');
    expect(screen.getByTestId('start-step-worktree')).toHaveTextContent('Worktree ready');
    expect(screen.queryByTestId('start-step-session')).not.toBeInTheDocument();
    await act(async () => { finish({ sessionId: 'child', platform: 'r-machine:opencode', remoteId: 'machine', directory: '/wt', firstMessageSent: true }); await sent; });
    expect(navigate).toHaveBeenCalledWith('/session/child', { replace: true });
    expect(mocks.progress.size).toBe(0);
    // The session view keeps showing them until the first message arrives.
    expect(startHandoffs.get('child')).toEqual({ prompt: 'Fix login', steps: { platform: 'active', worktree: 'done' } });
  });

  it('keeps the draft and route when /archive cannot persist its deletion', async () => {
    mount();
    await ready();
    saveDraft('new', 'unsent text');
    await transact(['drafts', 'texts'], 'readonly', (tx) => tx.get('drafts', 'new'));
    const fail = vi.spyOn(IDBObjectStore.prototype, 'put').mockImplementation(() => { throw new Error('storage failed'); });
    try {
      await act(async () => { await expect(composer.onCommand!('archive', '')).rejects.toThrow('storage failed'); });
      expect(getConversationDraft('new')).toBeTruthy();
      expect(getDraft('new')).toBe('unsent text');
      expect(navigate).not.toHaveBeenCalled();
      expect(screen.getByRole('alert')).toHaveTextContent('Could not discard the draft');
    } finally { fail.mockRestore(); }
    await act(() => composer.onCommand!('archive', ''));
    expect(getConversationDraft('new')).toBeUndefined();
    expect(navigate).toHaveBeenCalledWith('/session/new', { replace: true });
  });

  it('keeps ocman built-ins out of the first submission ', async () => {
    mount();
    await ready();
    await act(() => composer.onCommand!('rename', 'x'));
    expect(mocks.start).not.toHaveBeenCalled();
    expect(screen.getByRole('alert')).toHaveTextContent('/rename needs an existing conversation');
  });

  it.each([['machine', 'r-machine:claudecode'], ['local', 'claudecode']])('picking a %s model of another platform moves to %s with its agents, keeping the model and draft', async (remoteId, platform) => {
    const claude = {
      platform: 'claudecode', liveConnection: true, defaultAgent: '', defaultModel: 'claudecode:anthropic/haiku', agents: [{ name: 'reviewer', mode: 'subagent' }],
      commands: [], models: { hasProviders: true, models: [{ platform: 'claudecode', provider: 'anthropic', model: 'haiku' }, { platform: 'claudecode', provider: 'anthropic', model: 'opus' }] },
    };
    const view = mount({ directory: '/repo', remoteId, platform: remoteId === 'local' ? 'opencode' : 'r-machine:opencode' });
    await waitFor(() => expect(composer.agentsLoaded).toBe(true));
    act(() => composer.onAgentChange!('build'));
    act(() => composer.onModelChange!('claudecode:anthropic/opus'));
    expect(navigate).toHaveBeenLastCalledWith(`/session/new?dir=%2Frepo${remoteId === 'local' ? '' : `&remoteId=${remoteId}`}&platform=${encodeURIComponent(platform)}&draftId=new`);
    saveDraft('new', 'Fix login');
    mocks.prepare.mockResolvedValueOnce({ ...claude, platform });
    view.rerender(<NewConversation params={{ directory: '/repo', remoteId, platform, draftId: 'new' }}
      composerRef={null} navigate={navigate} navigateToSession={navigateToSession} />);
    await waitFor(() => expect(composer.platform).toBe(platform));
    expect(composer.selectedModel).toBe('claudecode:anthropic/opus');
    expect(composer.selectedAgent).toBe('');
    expect(getDraft('new')).toBe('Fix login');
    mocks.start.mockClear();
    await act(() => composer.onSend!('Fix login'));
    expect(mocks.start).toHaveBeenCalledWith(expect.objectContaining({
      platform, remoteId, send: { message: 'Fix login', images: undefined, model: 'claudecode:anthropic/opus', agent: undefined, reasoning: undefined },
    }));
  });

  it('does not let an older completion unlock the current generation’s start', async () => {
    let finishOld!: (result: unknown) => void;
    let finishNew!: (result: unknown) => void;
    mocks.start.mockReturnValueOnce(new Promise((resolve) => { finishOld = resolve; }))
      .mockReturnValueOnce(new Promise((resolve) => { finishNew = resolve; }));
    const view = mount({ directory: '/repo', platform: 'r-machine:opencode', remoteId: 'machine', title: 'old' });
    await ready();
    let oldRequest!: void | Promise<void>;
    act(() => { oldRequest = composer.onSend!('old prompt'); });
    await waitFor(() => expect(mocks.start).toHaveBeenCalledTimes(1));
    view.rerender(<NewConversation params={{ directory: '/repo', platform: 'r-machine:opencode', remoteId: 'machine', title: 'new', draftId: 'second' }}
      composerRef={null} navigate={navigate} navigateToSession={navigateToSession} />);
    await ready();
    let newRequest!: void | Promise<void>;
    act(() => { newRequest = composer.onSend!('new prompt'); });
    await waitFor(() => expect(mocks.start).toHaveBeenCalledTimes(2));
    const child = { sessionId: 'child', platform: 'r-machine:opencode', remoteId: 'machine', directory: '/repo', firstMessageSent: true };
    await act(async () => { finishOld(child); await oldRequest; });
    await expect(composer.onSend!('duplicate prompt')).rejects.toThrow('already in progress');
    expect(mocks.start).toHaveBeenCalledTimes(2);
    await act(async () => { finishNew(child); await newRequest; });
  });

});
