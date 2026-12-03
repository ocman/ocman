// @vitest-environment jsdom
import { act, render, renderHook, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import type { ComposerProps } from '../../components/assistant/composerTypes';
import { clearDraft, getDraft, resetDraftTextsForTests, saveDraft } from '../../lib/composerDraft';
import { useLaunchProgressStore } from '../../lib/launchProgressStore';
import { listFailedSends } from '../../lib/failedSends';
import { clearFailedSends } from '../../test/failedSends';
import { useFirstSubmission } from './firstSubmission';
import { HeaderContext } from '../../lib/headerContext';
import { clearSettingsCache } from '../../lib/projectSettingsCache';
import { ModelPicker } from '../../components/assistant/ModelPicker';
import { describeModel } from '../../components/assistant/composerModel';
import { useComposerModel } from './useComposerModel';
import type { Message } from '../../lib/api';
import type { SessionMetadata } from '../../lib/sessionReducer';
import { getConversationDraft, rememberConversationDraft, useNewConversationDrafts } from '../../lib/newConversationDrafts';
import { transact } from '../../lib/draftDb';
import { queryClient } from '../../lib/queryClient';

const mocks = vi.hoisted(() => ({
  prepare: vi.fn(), start: vi.fn(), info: vi.fn(), worktrees: vi.fn(), baseRef: vi.fn(), post: vi.fn(), seed: vi.fn(),
  openWorktreeForm: vi.fn(), addFavorite: vi.fn(), removeFavorite: vi.fn(), settings: vi.fn(), caps: { shellExec: true },
  progress: new Set<(id: string, step: string, state: string) => void>(),
  selectConnection: undefined as undefined | ((id: string, compatible: boolean) => void),
  namedPlatforms: false, showModelPicker: false,
}));
vi.mock('./useConnectionSelection', async (importOriginal) => {
  const actual = await importOriginal<typeof import('./useConnectionSelection')>();
  return { useConnectionSelection: (...args: Parameters<typeof actual.useConnectionSelection>) => {
    mocks.selectConnection = args[2];
    return actual.useConnectionSelection(...args);
  } };
});
vi.mock('../../lib/useGlobalEvents', () => ({
  onSessionStartProgress: (cb: (id: string, step: string, state: string) => void) => {
    mocks.progress.add(cb);
    return () => mocks.progress.delete(cb);
  },
}));
vi.mock('../../lib/api', () => ({
  api: { prepareSession: mocks.prepare, startSession: mocks.start, addFavorite: mocks.addFavorite, removeFavorite: mocks.removeFavorite },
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

  it('loads a named platform tab catalog and submits the picked model on that exact account', async () => {
    mocks.namedPlatforms = true;
    mocks.showModelPicker = true;
    queryClient.clear();
    Element.prototype.scrollIntoView = vi.fn();
    const entries = ['work', 'personal'].map(name => ({ id: `cnx_${name}`, kind: 'codex', name, enabled: true, status: 'ready' }));
    vi.stubGlobal('fetch', vi.fn(async () => new Response(JSON.stringify({ supported: true, connections: entries }), { headers: { 'Content-Type': 'application/json' } })));
    const catalog = (account: string) => ({ platform: `r-machine:cnx_${account}`, agents: [], commands: [],
      defaultModel: `codex:openai/${account}`, models: { hasProviders: true, models: [{ platform: 'codex', provider: 'openai', model: account }] } });
    mocks.prepare.mockResolvedValue(catalog('work'));
    let view: ReturnType<typeof mount> | undefined;
    try {
      view = mount({ directory: '/repo', remoteId: 'machine', platform: 'r-machine:cnx_work' });
      await ready();
      expect(await screen.findByRole('tab', { name: 'work' })).toHaveAttribute('aria-selected', 'true');
      expect(screen.queryByText('Platform connection')).not.toBeInTheDocument();
      await userEvent.setup().click(screen.getByRole('tab', { name: 'personal' }));
      expect(navigate).toHaveBeenLastCalledWith(expect.stringContaining('platform=r-machine%3Acnx_personal'));
      let finish!: (value: ReturnType<typeof catalog>) => void;
      mocks.prepare.mockReturnValueOnce(new Promise(resolve => { finish = resolve; }));
      view.rerender(<NewConversation params={{ directory: '/repo', remoteId: 'machine', platform: 'r-machine:cnx_personal', draftId: 'new' }}
        composerRef={null} navigate={navigate} navigateToSession={navigateToSession} />);
      expect(await screen.findByText('Loading models...')).toBeVisible();
      expect(screen.queryByRole('option')).not.toBeInTheDocument();
      await act(async () => finish(catalog('personal')));
      expect(screen.getByRole('tab', { name: 'personal' })).toHaveAttribute('aria-selected', 'true');
      expect(mocks.prepare).toHaveBeenLastCalledWith({ directory: '/repo', remoteId: 'machine', platform: 'r-machine:cnx_personal' }, expect.any(AbortSignal));
      await userEvent.setup().click(screen.getByRole('option'));
      expect(composer.selectedModel).toBe('codex:openai/personal');
      await act(() => composer.onSend!('Use my personal account'));
      expect(mocks.start).toHaveBeenCalledWith(expect.objectContaining({ platform: 'r-machine:cnx_personal',
        send: expect.objectContaining({ model: 'codex:openai/personal' }) }));
    } finally {
      view?.unmount();
      vi.unstubAllGlobals();
      queryClient.clear();
    }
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
      defaultModel: 'codex:openai/model', models: { hasProviders: true, models: [{ platform: 'codex', provider: 'openai', model: 'model' }] } });
    const view = mount({ directory: '/repo', remoteId: 'machine', platform: 'r-machine:cnx_work' });
    try {
      await ready();
      await waitFor(() => expect(composer.modelPicker?.tabs).toBeDefined());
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

  it('hides the permission mode for platforms without rule support', async () => {
    mount();
    await ready();
    expect(composer.permissionControl).toBeUndefined();
  });

  it('uses the current checkout when the owner has no usable worktree base', async () => {
    mocks.baseRef.mockResolvedValue({ baseRef: '' });
    mount();
    await ready();
    expect(mocks.baseRef).toHaveBeenCalledWith('/api/worktree/default-base-ref?dir=%2Frepo&remoteId=machine', expect.any(AbortSignal));
    expect(composer.worktreesSupported).toBe(false);
    expect(composer.target).toBe('current');
    await act(() => composer.onSend!('First commit'));
    expect(mocks.start).toHaveBeenCalledWith(expect.objectContaining({ worktree: false }));
  });

  it.each([false, true])('replaces a retired remote default while preserving explicit picks (%s)', async (explicit) => {
    mocks.prepare.mockResolvedValue({
      platform: 'r-machine:opencode', liveConnection: true, defaultModel: 'openai/gpt-5.5',
      agents: [], commands: [], models: { hasProviders: true, models: [
        { provider: 'openai', model: 'gpt-5.5', isAvailable: true, isDefaultEligible: false },
        { provider: 'openai', model: 'gpt-6.1-sol', isAvailable: true, isDefaultEligible: true, isProviderDefault: true },
      ] },
    });
    mount();
    await ready();
    expect(composer.selectedModel).toBe('openai/gpt-6.1-sol');
    if (explicit) {
      act(() => composer.onModelChange!('openai/custom-deployment'));
      expect(composer.selectedModel).toBe('openai/custom-deployment');
    }
    await act(() => composer.onSend!('Use my custom model'));
    expect(mocks.start).toHaveBeenCalledWith(expect.objectContaining({ remoteId: 'machine',
      send: expect.objectContaining({ model: explicit ? 'openai/custom-deployment' : 'openai/gpt-6.1-sol' }) }));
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

  it.each([false, true])('submits destination defaults after an explicit cross-kind switch, preserving same-kind picks (%s)', async (compatible) => {
    const view = mount();
    await ready();
    act(() => {
      composer.onModelChange!('codex:openai/gpt');
      composer.onAgentChange!('build');
      composer.onReasoningChange!('high');
    });
    await act(() => mocks.selectConnection!('cnx_destination', compatible));
    mocks.prepare.mockResolvedValue({ platform: 'cnx_destination', defaultModel: compatible ? 'codex:openai/default' : 'claudecode:anthropic/sonnet', defaultAgent: compatible ? 'build' : 'assistant',
      agents: [{ name: compatible ? 'build' : 'assistant' }], commands: [], liveConnection: true, models: { hasProviders: true, models: [compatible
        ? { platform: 'codex', provider: 'openai', model: 'default' } : { platform: 'claudecode', provider: 'anthropic', model: 'sonnet' }] } });
    view.rerender(<NewConversation params={{ directory: '/repo', remoteId: 'machine', platform: 'cnx_destination', draftId: 'new' }} composerRef={null} navigate={navigate} navigateToSession={navigateToSession} />);
    await waitFor(() => expect(composer.platform).toBe('cnx_destination'));
    const images = [{ id: 'image', url: 'data:image/png;base64,aW1hZ2U=', mime: 'image/png', name: 'Keep this image' }];
    mocks.start.mockRejectedValueOnce(new Error('Temporary setup failure'));
    await act(async () => { await expect(composer.onSend!('Keep this prompt', images)).rejects.toThrow('Temporary setup failure'); });
    await act(() => composer.onSend!('Keep this prompt', images));
    expect(mocks.start).toHaveBeenCalledTimes(2);
    expect(mocks.start).toHaveBeenNthCalledWith(2, expect.objectContaining({ platform: compatible ? 'cnx_destination' : 'r-machine:claudecode', send: expect.objectContaining({
      images,
      model: compatible ? 'codex:openai/gpt' : 'claudecode:anthropic/sonnet', agent: compatible ? 'build' : 'assistant', reasoning: compatible ? 'high' : undefined,
    }) }));
  });

  it('restores pending clone consent and clones only on first submission without probing the missing checkout', async () => {
    rememberConversationDraft({ directory: '/repo', remoteId: 'machine', platform: 'r-machine:opencode', draftId: 'new',
      clone: { url: 'https://example.com/Org/Repo.git', source: { directory: '/source', remoteId: 'local' } } });
    mount();
    await ready();
    expect(mocks.start).not.toHaveBeenCalled();
    expect(mocks.info).not.toHaveBeenCalled();
    expect(mocks.worktrees).not.toHaveBeenCalled();
    expect(composer.machineSource).toEqual({ directory: '/source', remoteId: 'local' });
    expect(composer.target).toBe('current');
    expect(screen.getByRole('status')).toHaveTextContent('Local changes will not transfer');
    await act(() => composer.onSend!('Start on the new machine'));
    expect(mocks.start).toHaveBeenCalledWith(expect.objectContaining({ directory: '/repo', remoteId: 'machine', cloneUrl: 'https://example.com/Org/Repo.git', worktree: false }));
  });

  it('retires the original draft after Back skips the machine-switch render', async () => {
    mount();
    await ready();
    await act(() => composer.onMachineChange!({ dir: '/remote/repo', remoteId: 'box', remoteName: 'Box',
      platform: 'r-box:opencode', cloneUrl: 'https://example.com/repo.git' }));
    // Back restored the same props before the destination ever rendered.
    navigate.mockClear();
    await act(() => composer.onSend!('Stay in the original checkout'));
    expect(mocks.start).toHaveBeenCalledWith(expect.objectContaining({ remoteId: 'machine', cloneUrl: undefined }));
    expect(useNewConversationDrafts.getState().starts.new.replacementDraftId).toBeUndefined();
    expect(getConversationDraft('new')).toBeUndefined();
    expect(navigate).toHaveBeenCalledWith('/session/child', { replace: true });
  });

  it('uses project startup defaults and respects explicit composer choices', async () => {
    mocks.settings.mockResolvedValue({ models: ['prov/fallback'], off: false, defaultAgent: 'plan',
      defaults: { model: 'prov/start', agent: 'plan', worktree: 'current' } });
    mount();
    await ready();
    expect(composer.selectedModel).toBe('prov/start');
    expect(composer.activeAgent).toBe('plan');
    expect(composer.target).toBe('current');
    act(() => composer.onModelChange!('prov/manual'));
    act(() => composer.onAgentChange!('build'));
    act(() => composer.onTargetChange!('worktree'));
    await act(() => composer.onSend!('hello'));
    expect(mocks.start).toHaveBeenCalledWith(expect.objectContaining({ worktree: true,
      send: expect.objectContaining({ model: 'prov/manual', agent: 'build' }) }));
  });

  it('waits for project defaults when submitted before preparation finishes', async () => {
    let finish!: (value: unknown) => void;
    mocks.settings.mockReturnValue(new Promise((resolve) => { finish = resolve; }));
    mount();
    let submission!: Promise<void>;
    act(() => { submission = composer.onSend!('hello') as Promise<void>; });
    await act(async () => finish({ models: [], off: false, defaultAgent: 'plan', defaults: { model: 'prov/start', agent: 'plan', worktree: 'current' } }));
    await act(() => submission);
    expect(mocks.start).toHaveBeenCalledWith(expect.objectContaining({ worktree: false,
      send: expect.objectContaining({ model: 'prov/start', agent: 'plan' }) }));
  });

  it('refreshes inherited picks after project quick settings are saved', async () => {
    mount();
    await ready();
    mocks.settings.mockResolvedValue({ models: [], off: false, defaultAgent: 'plan', defaults: { model: 'prov/updated', agent: 'plan', worktree: 'current' } });
    act(() => clearSettingsCache());
    await waitFor(() => expect(composer.selectedModel).toBe('prov/updated'));
    expect(composer.target).toBe('current');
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

  it('shows the cached catalog immediately, refreshes it, and preserves picks made during refresh', async () => {
    const first = mount();
    await ready();
    first.unmount();
    let finish!: (catalog: unknown) => void;
    mocks.prepare.mockReturnValueOnce(new Promise((resolve) => { finish = resolve; }));
    mount();
    expect(composer.agentsLoaded).toBe(true);
    expect(composer.models).toContain('prov/big');
    expect(composer.selectedModel).toBe('prov/default');
    act(() => composer.onModelChange!('prov/manual'));
    act(() => composer.onAgentChange!('build'));
    await act(async () => finish({ platform: 'r-machine:opencode', agents: [{ name: 'fresh' }], commands: [],
      models: { models: [{ provider: 'prov', model: 'fresh' }] }, defaultModel: 'prov/fresh' }));
    expect(composer.models).toContain('prov/fresh');
    expect(composer.selectedModel).toBe('prov/manual');
    expect(composer.selectedAgent).toBe('build');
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

  it('restores each prepared draft selection and replaces only the draft that starts', async () => {
    const first = mount({ directory: '/repo', draftId: 'first' });
    await ready();
    act(() => {
      composer.onAgentChange!('plan');
      composer.onReasoningChange!('high');
      composer.onTargetChange!('current');
    });
    saveDraft('first', 'first prompt');
    first.unmount();
    const second = mount({ directory: '/repo', draftId: 'second' });
    await ready();
    expect(composer.selectedAgent).toBe('');
    act(() => composer.onModelChange!('prov/big'));
    saveDraft('second', 'second prompt');
    second.unmount();
    mount({ directory: '/repo', draftId: 'first' });
    await ready();
    expect(composer.selectedAgent).toBe('plan');
    expect(composer.selectedModel).toBe('prov/plan-model');
    expect(composer.selectedReasoning).toBe('high');
    expect(composer.target).toBe('current');
    expect(composer.draftKey).toBe('first');
    await act(async () => { await composer.onSend!('first prompt'); });
    expect(useNewConversationDrafts.getState().drafts.map((draft) => draft.draftId)).toEqual(['second']);
    expect(getDraft('second')).toBe('second prompt');
    expect(getDraft('first')).toBe('');
    expect(navigate).toHaveBeenCalledWith('/session/child', { replace: true });
  });

  it('submits the current checkout when a restored worktree is no longer available', async () => {
    rememberConversationDraft({ draftId: 'first', directory: '/repo', target: 'dir:/old/worktree' });
    mount({ directory: '/repo', draftId: 'first' });
    await ready();
    expect(composer.target).toBe('current');
    await act(async () => { await composer.onSend!('run here'); });
    expect(mocks.start).toHaveBeenCalledWith(expect.objectContaining({ directory: '/repo', worktree: false }));
  });

  it('does not carry an existing-worktree target to a different owner', async () => {
    mocks.worktrees.mockResolvedValue({ worktrees: [{ path: '/repo', main: true }, { path: '/repo/wt', branch: 'feat', main: false }] });
    const view = mount({ directory: '/repo', draftId: 'first' });
    await ready();
    act(() => composer.onTargetChange!('dir:/repo/wt'));
    await act(() => composer.onMachineChange!({ dir: '/repo', remoteId: 'box', remoteName: 'Box', platform: 'r-box:opencode' }));
    view.rerender(<NewConversation params={{ directory: '/repo', draftId: 'first', remoteId: 'box', platform: 'r-box:opencode' }}
      composerRef={null} navigate={navigate} navigateToSession={navigateToSession} />);
    await ready();
    expect(composer.target).toBe('current');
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

  it('seeds a completion received from another tab with its authoritative remote owner', () => {
    rememberConversationDraft({ draftId: 'peer', directory: '/repo', remoteId: 'box', platform: 'r-box:opencode' });
    useNewConversationDrafts.setState({ starts: { peer: { version: 0, text: '', sessionId: 'remote-child',
      createdSession: { sessionId: 'remote-child', platform: 'r-box:opencode', remoteId: 'box', directory: '/box/worktree' } } } });
    mount({ draftId: 'peer', directory: '/repo', remoteId: 'box', platform: 'r-box:opencode' });
    expect(mocks.seed).toHaveBeenCalledWith('remote-child', '/box/worktree', 'r-box:opencode', undefined, 'box');
    expect(navigate).toHaveBeenCalledWith('/session/remote-child', { replace: true });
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

  it('publishes the project (not the worktree) to the header', async () => {
    const setInfo = vi.fn();
    const { unmount } = render(
      <HeaderContext.Provider value={{ info: {}, setInfo }}>
        <NewConversation params={{ directory: '/src/.worktrees/repo/feat', remoteId: 'machine', draftId: 'new' }}
          composerRef={null} navigate={navigate} navigateToSession={navigateToSession} />
      </HeaderContext.Provider>,
    );
    expect(setInfo).toHaveBeenCalledWith({
      sessionId: 'new', sessionProject: 'src/repo', sessionProjectFull: '/src/.worktrees/repo/feat', sessionRemoteId: 'machine',
    });
    await waitFor(() => expect(composer.agentsLoaded).toBe(true));
    unmount();
    expect(setInfo).toHaveBeenLastCalledWith({});
  });

  it('reports catalog preparation failures and permits a subsequent refresh', async () => {
    mocks.prepare.mockRejectedValueOnce(new Error('catalog offline'));
    mount();
    expect(await screen.findByRole('alert')).toHaveTextContent('catalog offline');
    // Preparing only reads catalogs: it never reports an instance launch.
    expect(useLaunchProgressStore.getState().error).not.toBe('catalog offline');
    expect(composer.agentsLoaded).toBe(false);
    act(() => composer.onRefreshModels!());
    await waitFor(() => expect(composer.agentsLoaded).toBe(true));
  });

  it('does not flag historical models when prepared provider availability is unknown', async () => {
    mocks.prepare.mockResolvedValue({
      platform: 'r-machine:opencode', agents: [], commands: [], defaultModel: 'prov/custom',
      models: { hasProviders: false, models: [{ provider: 'prov', model: 'custom', isAvailable: false }] },
    });
    mount();
    await ready();
    expect(describeModel('prov/custom', composer.modelEntries).unavailable).toBe(false);
    Element.prototype.scrollIntoView = vi.fn();
    render(<ModelPicker open models={composer.models ?? []} modelEntries={composer.modelEntries} onSelect={vi.fn()} onClose={vi.fn()} />);
    expect(screen.queryByText('provider disconnected')).not.toBeInTheDocument();
    expect(screen.queryByText('Disconnected providers')).not.toBeInTheDocument();
    expect(screen.getByRole('option', { name: /custom/ })).toBeInTheDocument();
  });

  it('keeps a failed custom command as child-keyed retry state', async () => {
    mocks.post.mockRejectedValueOnce(new Error('command offline'));
    mount();
    await ready();
    await act(() => composer.onCommand!('review', 'main'));
    await waitFor(() => expect(useFirstSubmission.getState().entries.child).toMatchObject({ text: '/review main', error: 'command offline' }));
    expect(navigate).toHaveBeenCalledWith('/session/child', { replace: true });
  });

  it('prepares the directory on its owner and offers its catalog before any session exists', async () => {
    mount();
    // Usable immediately: a submission waits for the catalog instead.
    expect(composer.disabled).toBeFalsy();
    await ready();
    expect(mocks.prepare).toHaveBeenCalledWith({ directory: '/repo', remoteId: 'machine', platform: 'r-machine:opencode' }, expect.any(AbortSignal));
    expect(mocks.info).toHaveBeenCalledWith('/api/git/info?dir=%2Frepo&remoteId=machine', expect.any(AbortSignal));
    await waitFor(() => expect(composer.agentsLoaded).toBe(true));
    expect(composer.target).toBe('worktree');
    expect(composer.worktreesSupported).toBe(true);
    expect(composer.activeAgent).toBe('build');
    await waitFor(() => expect(composer.selectedModel).toBe('prov/default'));
    expect(composer.models).toEqual(['prov/default', 'prov/big']);
    expect(composer.commands).toEqual([{ name: 'review', description: 'Review', source: 'command' }]);
    expect(composer.sessionId).toBeUndefined();
    expect(composer.draftKey).toBe('new');
    expect(mocks.start).not.toHaveBeenCalled();
  });

  it('does not overwrite a deliberate model or agent selection with a delayed catalog', async () => {
    let finish!: (catalog: unknown) => void;
    mocks.prepare.mockReturnValueOnce(new Promise((resolve) => { finish = resolve; }));
    mount();
    act(() => composer.onModelChange!('p/manual'));
    act(() => composer.onAgentChange!('plan'));
    await act(async () => finish({ platform: 'r-machine:opencode', agents: [], commands: [], models: { models: [] }, projectDefaultModel: 'p/configured' }));
    expect(composer.selectedModel).toBe('p/manual');
    expect(composer.selectedAgent).toBe('plan');
  });

  it('uses the configured agent, refreshes on invalidation, and preserves an explicit pick', async () => {
    mocks.settings.mockResolvedValue({ defaultAgent: 'custom' });
    mocks.prepare.mockResolvedValue({ platform: 'r-machine:opencode', defaultAgent: 'build', agents: [{ name: 'build' }, { name: 'plan' }, { name: 'custom' }], commands: [], models: { models: [] } });
    mount();
    await ready();
    expect(composer.activeAgent).toBe('custom');
    mocks.settings.mockResolvedValue({ defaultAgent: 'plan' });
    act(() => clearSettingsCache());
    await waitFor(() => expect(composer.activeAgent).toBe('plan'));
    act(() => composer.onAgentChange!('build'));
    await act(() => composer.onSend!('implement'));
    expect(mocks.start).toHaveBeenCalledWith(expect.objectContaining({ send: expect.objectContaining({ agent: 'build' }) }));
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

  it('honours the current-checkout target and preserves an unsent prompt for retry', async () => {
    mocks.start.mockResolvedValue({ sessionId: 's2', platform: 'r-machine:opencode', remoteId: 'machine', directory: '/repo', firstMessageSent: false, firstMessageError: 'boom' });
    mount();
    await ready();
    act(() => composer.onTargetChange!('current'));
    act(() => composer.onReasoningChange!('high'));
    await act(() => composer.onSend!('Fix login'));
    expect(mocks.start).toHaveBeenCalledWith(expect.objectContaining({ worktree: false }));
    expect(listFailedSends('s2')).toEqual([expect.objectContaining({ text: 'Fix login', error: 'boom', reasoning: 'high' })]);
    expect(startModels.get('s2')).toBe('prov/default');
    expect(navigate).toHaveBeenCalledWith('/session/s2', { replace: true });
    // Failed-send recovery owns the prompt; a handoff would resurrect it on Dismiss.
    expect(startHandoffs.has('s2')).toBe(false);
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

  it('runs a platform command on the new session itself, and surfaces start failures', async () => {
    mocks.post.mockResolvedValue(undefined);
    const first = mount();
    await ready();
    await act(() => composer.onCommand!('review', 'main'));
    expect(startModels.get('child')).toBe('prov/default');
    expect(mocks.start).toHaveBeenCalledWith(expect.objectContaining({ prompt: '/review main', send: undefined }));
    await waitFor(() => expect(mocks.post).toHaveBeenCalledWith('/api/session/child/command?platform=r-machine%3Aopencode',
      expect.objectContaining({ command: 'review', arguments: 'main' }), { parseJSON: false }));
    first.unmount();
    const shell = mount({ directory: '/repo', draftId: 'shell' });
    await ready();
    // Each start creates its own session; a session's first delivery runs once.
    mocks.start.mockResolvedValueOnce({ sessionId: 'shell-child', platform: 'r-machine:opencode', remoteId: 'machine', directory: '/repo', firstMessageSent: true, firstMessageError: '' });
    await act(() => composer.onShell!('ls'));
    expect(startModels.get('shell-child')).toBe('prov/default');
    await waitFor(() => expect(mocks.post).toHaveBeenCalledWith('/api/session/shell-child/shell?platform=r-machine%3Aopencode', { command: 'ls', agent: 'build' }, { parseJSON: false }));

    shell.unmount();
    mount({ directory: '/repo', draftId: 'failure' });
    await ready();
    mocks.start.mockRejectedValueOnce(new Error('worktree create/launch failed'));
    let failure: unknown;
    await act(async () => { await Promise.resolve(composer.onSend!('again')).catch((err: unknown) => { failure = err; }); });
    expect(String(failure)).toContain('worktree create/launch failed');
    expect(screen.getByRole('alert')).toHaveTextContent('worktree create/launch failed');
    // A failed start removes the pending prompt; the draft stays in the composer.
    expect(screen.queryByTestId('pending-prompt')).not.toBeInTheDocument();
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

  it.each(['Fix login', ''])('shows screenshots with the temporary prompt %j and retains them on navigation', async (text) => {
    let finish!: (value: unknown) => void;
    mocks.start.mockReturnValueOnce(new Promise((resolve) => { finish = resolve; }));
    const view = mount();
    await ready();
    const images = [{ url: 'data:image/png;base64,abc', mime: 'image/png' }];
    let sent!: Promise<void>;
    act(() => { sent = Promise.resolve(composer.onSend!(text, images)); });
    expect(screen.getByRole('img', { name: 'Image' })).toHaveAttribute('src', images[0].url);
    await waitFor(() => expect(mocks.start).toHaveBeenCalled());
    view.unmount();
    mount();
    expect(screen.getByRole('img', { name: 'Image' })).toHaveAttribute('src', images[0].url);
    await act(async () => { finish({ sessionId: 'child', platform: 'r-machine:opencode', remoteId: 'machine', directory: '/wt', firstMessageSent: true }); await sent; });
    expect(startHandoffs.get('child')).toMatchObject({ prompt: text, images });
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

  it.each([false, true])('closes a draft with /archive without starting a session, another draft: %s', async (another) => {
    if (another) rememberConversationDraft({ draftId: 'other', directory: '/other' });
    mount();
    await ready();
    saveDraft('new', 'unsent text');
    await act(() => composer.onCommand!('archive', ''));
    expect(getConversationDraft('new')).toBeUndefined();
    expect(getDraft('new')).toBe('');
    expect(navigate).toHaveBeenCalledWith(another ? '/session/new?dir=%2Fother&draftId=other' : '/session/new', { replace: true });
    expect(mocks.start).not.toHaveBeenCalled();
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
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

  it('keeps ocman built-ins out of the first submission and opens the worktree form for /wt', async () => {
    mount();
    await ready();
    await act(() => composer.onCommand!('wt', 'feature-x'));
    expect(mocks.openWorktreeForm).toHaveBeenCalledWith({ projectDir: '/repo', branch: 'feature-x', remoteId: 'machine' });
    await act(() => composer.onCommand!('rename', 'x'));
    expect(mocks.start).not.toHaveBeenCalled();
    expect(screen.getByRole('alert')).toHaveTextContent('/rename needs an existing conversation');
  });

  it('switches machines by re-pointing the route', async () => {
    mount();
    await ready();
    await act(() => composer.onMachineChange!({ remoteId: 'box', remoteName: 'Box', platform: 'r-box:opencode', dir: '/other/repo' }));
    expect(navigate).toHaveBeenCalledWith('/session/new?dir=%2Fother%2Frepo&remoteId=box&platform=r-box%3Aopencode&draftId=new');
    expect(mocks.start).not.toHaveBeenCalled();
  });

  it('re-points the route to the platform of a picked model, keeping the selection', async () => {
    mount();
    await waitFor(() => expect(composer.disabled).toBe(false));
    act(() => composer.onModelChange!('claudecode:anthropic/sonnet'));
    expect(navigate).toHaveBeenCalledWith('/session/new?dir=%2Frepo&remoteId=machine&platform=r-machine%3Aclaudecode&draftId=new');
    expect(composer.selectedModel).toBe('claudecode:anthropic/sonnet');
    expect(mocks.start).not.toHaveBeenCalled();
  });

  it('starts on the platform of a custom model reference', async () => {
    mocks.prepare.mockResolvedValue({ platform: 'claudecode', defaultModel: 'claudecode:anthropic/sonnet', defaultAgent: '', agents: [], commands: [],
      models: { hasProviders: true, models: [{ platform: 'claudecode', provider: 'anthropic', model: 'sonnet' }] } });
    mount({ directory: '/repo', remoteId: 'local', platform: 'claudecode' });
    await ready();
    act(() => composer.onModelChange!('claudecode:anthropic/custom-deployment'));
    expect(composer.selectedModel).toBe('claudecode:anthropic/custom-deployment');
    await act(() => composer.onSend!('custom prompt'));
    expect(mocks.start).toHaveBeenCalledWith(expect.objectContaining({ platform: 'claudecode',
      send: expect.objectContaining({ model: 'claudecode:anthropic/custom-deployment' }) }));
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

  it('reports a failed target lookup with a retry', async () => {
    mocks.info.mockRejectedValueOnce(new Error('offline'));
    mount();
    expect(await screen.findByRole('alert')).toHaveTextContent('offline');
    // The target is unknown, so sending is blocked until the lookup succeeds.
    expect(composer.worktreesSupported).toBe(false);
    mocks.info.mockResolvedValue({ '/repo': { branch: 'main' } });
    act(() => screen.getByRole('button', { name: 'Retry' }).click());
    await waitFor(() => expect(composer.worktreesSupported).toBe(true));
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  });
});
