// @vitest-environment jsdom
import { afterEach, describe, expect, it } from 'vitest';
import { act, renderHook } from '@testing-library/react';
import { snapshotConversationView, useSessionCollapseAgentActivity, useSessionConversationView } from './conversationView';
import { useUiStore } from './uiStore';

const initial = useUiStore.getState();

afterEach(() => {
  useUiStore.setState({
    collapseAgentActivity: initial.collapseAgentActivity,
    sessionCollapseAgentActivity: initial.sessionCollapseAgentActivity,
  });
});

describe('per-session conversation view', () => {
  it('follows the global preference until a session overrides it', () => {
    useUiStore.setState({ collapseAgentActivity: true, sessionCollapseAgentActivity: {} });
    const effective = renderHook(() => useSessionCollapseAgentActivity('a'));
    const view = renderHook(() => useSessionConversationView('a'));
    expect(effective.result.current).toBe(true);
    expect(view.result.current).toBeUndefined();

    act(() => useUiStore.getState().setSessionCollapseAgentActivity('a', false));
    expect(effective.result.current).toBe(false);
    expect(view.result.current).toEqual({ collapseAgentActivity: false });
  });

  it('snapshots the session override for share links', () => {
    useUiStore.setState({ collapseAgentActivity: false, sessionCollapseAgentActivity: { a: true } });
    expect(snapshotConversationView('a').collapseAgentActivity).toBe(true);
    expect(snapshotConversationView('b').collapseAgentActivity).toBe(false);
    expect(snapshotConversationView().collapseAgentActivity).toBe(false);
  });
});
