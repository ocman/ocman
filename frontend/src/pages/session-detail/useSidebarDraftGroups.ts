import { useLocation } from 'react-router-dom';
import { fuzzyMatch } from '../../lib/format';
import { useNewConversationDrafts } from '../../lib/newConversationDrafts';
import { useProjectIdentityIndex } from '../../lib/useProjectIdentityIndex';
import { orderSidebarProjectGroups } from './useSidebarProjectGroups';
import type { SidebarProjectGroup } from './SessionSidebar';

export function useSidebarDraftGroups(groups: SidebarProjectGroup[], searchQuery: string) {
  const stored = useNewConversationDrafts((state) => state.drafts);
  const drafts = stored.filter((draft) => !draft.draftId.startsWith('ocm_'));
  const location = useLocation();
  const activeId = location.pathname === '/session/new' ? new URLSearchParams(location.search).get('draftId') || 'new' : null;
  const identity = useProjectIdentityIndex(groups.map((group) => ({ ...group, projectKey: group.key })), drafts);
  if (!drafts.length) return { groups, hasDrafts: groups.some((group) => !!group.drafts?.length) };
  const result = groups.map((group) => ({ ...group, drafts: [] as typeof drafts }));
  for (const draft of drafts) {
    const target = identity(draft.directory, draft.remoteId);
    const query = searchQuery.trim();
    if (draft.draftId !== activeId && query && !fuzzyMatch(query,
      `${draft.title || ''} ${draft.directory} ${target.directory} ${draft.remoteId || 'local'}`)) continue;
    let group = result.find((group) => (group.key ?? group.directory) === target.key);
    if (!group) {
      group = { ...target, platform: draft.platform, sessions: [], drafts: [] };
      result.push(group);
    }
    group.drafts.push(draft);
  }
  return { groups: orderSidebarProjectGroups(result), hasDrafts: true };
}
