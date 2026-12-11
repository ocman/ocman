import { useCallback, useState } from 'react';
import type { ConversationDraft } from '../../lib/newConversationDrafts';
import { NEW_SESSION_ID, newSessionPath } from '../../lib/newSessionPath';
import { basePlatform, splitModelRef } from '../../lib/modelRef';
import type { SessionTarget } from '../../components/assistant/ComposerSelectorRow';
import type { NewConversationProps } from './NewConversation';

/** Explicit connection switches differ from routes updated by a model pick. */
export function useConversationSelections(params: NewConversationProps['params'], saved: ConversationDraft | undefined, navigate: NewConversationProps['navigate']) {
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
  const selectConnection = useCallback((id: string, compatible: boolean) => {
    if (!compatible || (modelAccount.startsWith('cnx_') && modelAccount !== basePlatform(id))) {
      setSelectedModel(''); setSelectedReasoning('');
    }
    if (!compatible) setSelectedAgent('');
    navigate(newSessionPath({ ...params, draftId: params.draftId || NEW_SESSION_ID, platform: id }));
  }, [params, navigate, modelAccount]);
  return { selectedModel, setSelectedModel, selectedAgent, setSelectedAgent, selectedReasoning, setSelectedReasoning,
    targetPick, setTarget, permissionMode, setPermissionMode, selectConnection };
}
