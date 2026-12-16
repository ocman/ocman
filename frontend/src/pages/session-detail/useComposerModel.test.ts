// @vitest-environment jsdom

import { act, renderHook } from '@testing-library/react';
import { StrictMode } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import type { AgentInfo, Message, Part } from '../../lib/api';
import type { SessionMetadata } from '../../lib/sessionReducer';
import { getProjectModel } from '../../lib/projectModel';
import { getSessionModel, saveSessionModel, queueSessionModel } from '../../lib/sessionModel';
import { useComposerModel, type UseComposerModelOptions } from './useComposerModel';
import { startModels } from './startHandoffs';
import { queryClient } from '../../lib/queryClient';

const session = { id: 's1', directory: '/repo', defaultModel: 'prov/default' } as SessionMetadata;
const turnOn = (model: string): Message[] => [
  { id: 'u1', sessionId: 's1', timeCreated: 1, data: { role: 'user' } } as Message,
  {
    id: 'a1', sessionId: 's1', timeCreated: 2,
    data: { role: 'assistant', providerID: model.split('/')[0], modelID: model.split('/')[1] },
  } as unknown as Message,
];

function opts(over: Partial<UseComposerModelOptions> = {}): UseComposerModelOptions {
  return {
    id: 's1',
    session,
    messages: [],
    parts: [] as Part[],
    modelOptions: ['prov/default', 'prov/other'],
    agents: [{ name: 'coder', model: 'prov/agent-model' } as AgentInfo],
    setSelectedModel: vi.fn(),
    setSelectedAgent: vi.fn(),
    setSelectedReasoning: vi.fn(),
    ...over,
  };
}

describe('useComposerModel', () => {
  it('uses the native model kind for a named account without changing its routing key', () => {
    queryClient.setQueryData(['capabilities'], { platforms: [{ id: 'r-box:cnx_work', kind: 'claudecode' }] });
    const o = opts({ session: { ...session, platform: 'r-box:cnx_work' } });
    startModels.set('s1', 'claudecode:anthropic/opus');
    const view = renderHook(() => useComposerModel(o));
    expect(view.result.current.activeModel).toBe('anthropic/opus');
    expect(o.setSelectedModel).toHaveBeenCalledWith('anthropic/opus');
    expect(o.session?.platform).toBe('r-box:cnx_work');
    view.unmount();
    queryClient.clear();
  });
  beforeEach(() => { localStorage.clear(); startModels.clear(); });

  it('does not seed while session still belongs to the previous route id', () => {
    const o = opts({ id: 's2' });
    renderHook(() => useComposerModel(o));
    expect(o.setSelectedModel).not.toHaveBeenCalled();
  });

  it('reopens an errored turn using the last real model', () => {
    const o = opts({
      session: { ...session, platform: 'claudecode', defaultModel: '<synthetic>' },
      messages: [...turnOn('anthropic/haiku'), ...turnOn('anthropic/<synthetic>').map((message) => ({ ...message, id: `${message.id}-error` }))],
    });
    const { result } = renderHook(() => useComposerModel(o));
    expect(result.current.activeModel).toBe('anthropic/haiku');
    expect(o.setSelectedModel).toHaveBeenCalledWith('anthropic/haiku');
    expect(result.current.composerModels).not.toContain('<synthetic>');
    expect(result.current.composerModels).not.toContain('anthropic/<synthetic>');
  });

  it('preserves the handed-off model when StrictMode replays seed effects', () => {
    startModels.set('s1', 'prov/chosen');
    const o = opts();
    const { result } = renderHook(() => useComposerModel(o), { wrapper: StrictMode });
    expect(result.current.composerModels).toContain('prov/chosen');
    expect(o.setSelectedModel).toHaveBeenLastCalledWith('prov/chosen');
    expect(startModels.has('s1')).toBe(false);
  });

  it('persists a manual model change and resets reasoning', () => {
    const o = opts();
    const { result } = renderHook(() => useComposerModel(o));
    act(() => result.current.handleModelChange('prov/other'));
    expect(o.setSelectedModel).toHaveBeenLastCalledWith('prov/other');
    expect(o.setSelectedReasoning).toHaveBeenCalledWith('');
    expect(getProjectModel('/repo')).toBe('prov/other');
  });

  it.each(['model', 'agent'])('restores an explicit %s pick after reopening despite different history', (picker) => {
    const o = opts();
    const view = renderHook(() => useComposerModel(o));
    act(() => {
      if (picker === 'model') view.result.current.handleModelChange('prov/chosen');
      else view.result.current.handleAgentChange('coder');
    });
    view.unmount();

    const reopened = opts({ messages: turnOn('prov/other') });
    const { result } = renderHook(() => useComposerModel(reopened));
    const expected = picker === 'model' ? 'prov/chosen' : 'prov/agent-model';
    expect(reopened.setSelectedModel).toHaveBeenLastCalledWith(expected);
    expect(result.current.composerModels).toContain(expected);
  });

  it('keeps explicit choices isolated when navigating between sessions in one project', () => {
    const o = opts();
    const { result, rerender } = renderHook(useComposerModel, { initialProps: o });
    act(() => result.current.handleModelChange('prov/first'));
    rerender({ ...o, id: 's2', session: { ...session, id: 's2' } });
    act(() => result.current.handleModelChange('prov/second'));
    rerender({ ...o, messages: turnOn('prov/other') });
    expect(o.setSelectedModel).toHaveBeenLastCalledWith('prov/first');
  });

  it('remembers the first submission model after its handoff is consumed', () => {
    startModels.set('s1', 'prov/chosen');
    const first = renderHook(() => useComposerModel(opts()));
    first.unmount();
    const reopened = opts({ messages: turnOn('prov/other') });
    renderHook(() => useComposerModel(reopened));
    expect(reopened.setSelectedModel).toHaveBeenLastCalledWith('prov/chosen');
  });

  it('does not persist a model inferred from history', () => {
    renderHook(() => useComposerModel(opts({ messages: turnOn('prov/other') })));
    expect(getSessionModel('s1')).toBe('');
  });

  it('applies the agent model when the agent defines one', () => {
    const o = opts();
    const { result } = renderHook(() => useComposerModel(o));
    act(() => result.current.handleAgentChange('coder'));
    expect(o.setSelectedAgent).toHaveBeenCalledWith('coder');
    expect(o.setSelectedModel).toHaveBeenLastCalledWith('prov/agent-model');
    vi.mocked(o.setSelectedModel).mockClear();
    act(() => result.current.handleAgentChange('unknown'));
    expect(o.setSelectedModel).not.toHaveBeenCalled();
  });

  it.each(['model', 'agent'])('discards a pending start model after a deliberate %s change', (picker) => {
    startModels.set('s1', 'prov/chosen');
    const o = opts({ session: null });
    const { result, rerender } = renderHook(useComposerModel, { initialProps: o });
    act(() => {
      if (picker === 'model') result.current.handleModelChange('prov/other');
      else result.current.handleAgentChange('coder');
    });
    expect(startModels.has('s1')).toBe(false);
    rerender({ ...o, session });
    expect(o.setSelectedModel).toHaveBeenCalledTimes(1);
    expect(o.setSelectedModel).toHaveBeenCalledWith(picker === 'model' ? 'prov/other' : 'prov/agent-model');
  });

  it('resets the stale selection when the conversation moves platforms under the same id', () => {
    const o = opts({ session: { ...session, platform: 'first', defaultModel: 'prov/old' } });
    const view = renderHook((props: UseComposerModelOptions) => useComposerModel(props), { initialProps: o });
    act(() => { view.result.current.handleAgentChange('coder'); });
    vi.mocked(o.setSelectedModel).mockClear();
    vi.mocked(o.setSelectedAgent).mockClear();
    vi.mocked(o.setSelectedReasoning).mockClear();
    view.rerender({ ...o, session: { ...session, platform: 'second', defaultModel: 'dest/new' } });
    expect(o.setSelectedAgent).toHaveBeenCalledWith('');
    expect(o.setSelectedReasoning).toHaveBeenCalledWith('');
    expect(o.setSelectedModel).toHaveBeenLastCalledWith('dest/new');
  });

  it('keeps an adopted platform selection across the same-id cutover', () => {
    const o = opts({ session: { ...session, platform: 'first', defaultModel: 'prov/old' } });
    const view = renderHook((props: UseComposerModelOptions) => useComposerModel(props), { initialProps: o });
    act(() => { view.result.current.adoptPlatform('second', 'dest/picked', 'high'); });
    expect(o.setSelectedModel).toHaveBeenLastCalledWith('dest/picked');
    expect(o.setSelectedReasoning).toHaveBeenLastCalledWith('high');
    vi.mocked(o.setSelectedModel).mockClear();
    vi.mocked(o.setSelectedReasoning).mockClear();
    view.rerender({ ...o, session: { ...session, platform: 'second', defaultModel: 'dest/new' } });
    expect(o.setSelectedModel).not.toHaveBeenCalled();
    expect(o.setSelectedReasoning).not.toHaveBeenCalled();
  });

  it.each([false, true])('uses the queued return model for the next send unless superseded (newer pick: %s)', (newer) => {
    const o = opts({ session: { ...session, platform: 'first' } });
    const view = renderHook(useComposerModel, { initialProps: o });
    act(() => view.result.current.handleModelChange('prov/old'));
    view.rerender({ ...o, session: { ...session, platform: 'second' } });
    queueSessionModel('s1', 'first', 'prov/queued');
    expect(getSessionModel('s1', 'first')).toBe('prov/old');
    if (newer) saveSessionModel('s1', 'prov/newer', 'first');
    view.rerender({ ...o, messages: turnOn('prov/queued') });
    const expected = newer ? 'prov/newer' : 'prov/queued';
    expect(o.setSelectedModel).toHaveBeenLastCalledWith(expected);
    expect(getSessionModel('s1', 'first')).toBe(expected);
  });

  it('keeps a destination model another tab adopted when observing the cutover', () => {
    const o = opts({ session: { ...session, platform: 'first', defaultModel: 'prov/old' } });
    const view = renderHook((props: UseComposerModelOptions) => useComposerModel(props), { initialProps: o });
    act(() => { view.result.current.handleModelChange('prov/mine'); });
    // The adopting tab stores the destination pick before this tab sees the cutover.
    saveSessionModel('s1', 'dest/picked', 'second');
    view.rerender({ ...o, session: { ...session, platform: 'second', defaultModel: 'dest/new' } });
    expect(o.setSelectedModel).toHaveBeenLastCalledWith('dest/picked');
    expect(getSessionModel('s1', 'second')).toBe('dest/picked');
    expect(getSessionModel('s1', 'first')).toBe('prov/mine');
  });
});
