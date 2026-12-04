import { createContext, useContext } from 'react';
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

export function snapshotConversationView(): ConversationView {
  const { showToolDetails, compactToolCalls, collapseAgentActivity, showReasoning, showMessageMetadata } = useUiStore.getState();
  return { showToolDetails, compactToolCalls, collapseAgentActivity, showReasoning, showMessageMetadata };
}
