// @vitest-environment jsdom
import { act, renderHook } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import type { AgentInfo } from '../../lib/api';
import { useComposerPickers, type UseComposerPickersOptions } from './useComposerPickers';

function setup(over: Partial<UseComposerPickersOptions> = {}) {
  const el = document.createElement('textarea');
  document.body.appendChild(el);
  const o: UseComposerPickersOptions = {
    inputRef: { current: el },
    sessionIdRef: { current: 's1' },
    scheduleDraftSave: vi.fn(),
    models: ['anthropic/claude-opus', 'openai/gpt-5', 'other/gpt-5'],
    agents: [{ name: 'build' } as AgentInfo],
    agentOptions: ['build', 'plan'],
    onModelChange: vi.fn(),
    onAgentChange: vi.fn(),
    onRefreshModels: vi.fn(),
    ...over,
  };
  return { o, el, ...renderHook(() => useComposerPickers(o)) };
}

describe('useComposerPickers', () => {
  it('ignores picker requests and direct agent names when selection is unsupported', () => {
    const { o, result } = setup({ agentSelection: false });
    act(() => result.current.openAgentPicker(''));
    act(() => result.current.openAgentPicker('build'));
    expect(result.current.agent.open).toBe(false);
    expect(o.onAgentChange).not.toHaveBeenCalled();
  });
  it('applies a unique model/agent arg directly, otherwise opens the picker', () => {
    const { o, result } = setup();
    act(() => result.current.openModelPicker('Claude-Opus'));
    expect(o.onModelChange).toHaveBeenCalledWith('anthropic/claude-opus');
    expect(result.current.model.open).toBe(false);

    act(() => result.current.openModelPicker('gpt-5')); // ambiguous
    expect(result.current.model.open).toBe(true);
    expect(result.current.model.query).toBe('gpt-5');
    expect(o.onRefreshModels).toHaveBeenCalled();
    act(() => result.current.model.close());
    expect(result.current.model.open).toBe(false);

    act(() => result.current.openAgentPicker('PLAN'));
    expect(o.onAgentChange).toHaveBeenCalledWith('plan');
    act(() => result.current.openAgentPicker('nope'));
    expect(result.current.agent.open).toBe(true);
    expect(result.current.agent.query).toBe('nope');
  });

});
