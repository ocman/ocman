import { createContext, useContext, useMemo } from 'react';
import { useUiStore } from './uiStore';

export interface ConversationView {
  showToolDetails: boolean;
  compactToolCalls: boolean;
  collapseAgentActivity: boolean;
  showReasoning: boolean;
  showMessageMetadata: boolean;
}

export const ConversationViewContext = createContext<Partial<ConversationView> | undefined>(undefined);

export function useConversationViewSetting(key: keyof ConversationView): boolean {
  const shared = useContext(ConversationViewContext)?.[key];
  const local = useUiStore((state) => state[key]);
  return typeof shared === 'boolean' ? shared : local;
}

/** Effective collapse-agent-activity value for one session. */
export function useSessionCollapseAgentActivity(sessionId: string): boolean {
  return useUiStore((state) => state.sessionCollapseAgentActivity[sessionId] ?? state.collapseAgentActivity);
}

/** Per-session overrides to provide through ConversationViewContext. */
export function useSessionConversationView(sessionId: string): Partial<ConversationView> | undefined {
  const override = useUiStore((state) => state.sessionCollapseAgentActivity[sessionId]);
  return useMemo(() => override === undefined ? undefined : { collapseAgentActivity: override }, [override]);
}

export function snapshotConversationView(sessionId?: string): ConversationView {
  const { showToolDetails, compactToolCalls, collapseAgentActivity, showReasoning, showMessageMetadata, sessionCollapseAgentActivity } = useUiStore.getState();
  return {
    showToolDetails, compactToolCalls, showReasoning, showMessageMetadata,
    collapseAgentActivity: (sessionId === undefined ? undefined : sessionCollapseAgentActivity[sessionId]) ?? collapseAgentActivity,
  };
}
