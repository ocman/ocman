import { useState } from 'react';
import type { ConversationDraft } from '../../lib/newConversationDrafts';
import { basePlatform, splitModelRef } from '../../lib/modelRef';
import type { SessionTarget } from '../../components/assistant/ComposerSelectorRow';
import type { NewConversationProps } from './NewConversation';

/** Draft selections; a route moved to another account drops picks made for the old one. */
export function useConversationSelections(params: NewConversationProps['params'], saved: ConversationDraft | undefined) {
  const [selectedModel, setSelectedModel] = useState(saved?.model || '');
  const [selectedAgent, setSelectedAgent] = useState(saved?.agent || '');
  const [selectedReasoning, setSelectedReasoning] = useState(saved?.reasoning || '');
  const [targetPick, setTarget] = useState<SessionTarget | undefined>(saved?.target as SessionTarget | undefined);
  const [permissionMode, setPermissionMode] = useState(saved?.permissionMode || 'default');
  // Model-driven route changes retain the pick; machine changes cannot reuse it.
  const machineKey = JSON.stringify([params.remoteId || 'local', params.directory]);
  const [selectionKey, setSelectionKey] = useState(machineKey);
  const [routeAccount, setRouteAccount] = useState(params.platform);
  const modelAccount = splitModelRef(selectedModel).platform;
  if (routeAccount !== params.platform) {
    setRouteAccount(params.platform);
    if (modelAccount.startsWith('cnx_') && (!params.platform || modelAccount !== basePlatform(params.platform))) {
      setSelectedModel(''); setSelectedAgent(''); setSelectedReasoning('');
    }
  }
  if (selectionKey !== machineKey) {
    setSelectionKey(machineKey);
    setSelectedModel(''); setSelectedAgent(''); setSelectedReasoning('');
    setTarget(saved?.target as SessionTarget | undefined);
  }
  return { selectedModel, setSelectedModel, selectedAgent, setSelectedAgent, selectedReasoning, setSelectedReasoning,
    targetPick, setTarget, permissionMode, setPermissionMode };
}
