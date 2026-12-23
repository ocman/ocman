import { useLayoutEffect, useRef, useState } from 'react';
import { useLocation, useNavigate } from 'react-router-dom';
import { ArchiveButton } from '../../components/ArchiveButton';
import { StatusBadge } from '../../components/StatusBadge';
import { InlineAlert } from '../../components/InlineAlert';
import { shortPath, fuzzyMatch, relativeTime } from '../../lib/format';
import { newSessionPath } from '../../lib/newSessionPath';
import { useNewConversationDrafts, type ConversationDraft } from '../../lib/newConversationDrafts';
import { discardBackendDraft } from '../../lib/backendConversationDrafts';
import './SidebarConversationDrafts.css';
import { SidebarRow } from './SidebarRow';
import { navigateAfterDraftDiscard } from './navigateAfterDraftDiscard';

export function SidebarConversationDrafts({ searchQuery, drafts: supplied }: { searchQuery: string; drafts?: ConversationDraft[] }) {
  const stored = useNewConversationDrafts((state) => state.drafts);
  const drafts = supplied ?? stored;
  return drafts.length ? <DraftRows drafts={drafts} searchQuery={supplied ? '' : searchQuery} /> : null;
}

function DraftRows({ drafts, searchQuery }: { drafts: ConversationDraft[]; searchQuery: string }) {
  const navigate = useNavigate();
  const location = useLocation();
  const currentLocation = useRef<typeof location | undefined>(location);
  useLayoutEffect(() => { currentLocation.current = location; return () => { currentLocation.current = undefined; }; }, [location]);
  const [failed, setFailed] = useState<{ draftId: string; message: string }>();
  const [discarding, setDiscarding] = useState<string>();
  const discard = async (draft: ConversationDraft) => {
    setFailed(undefined);
    setDiscarding(draft.draftId);
    try {
      // Only a stored discard moves on; a failure keeps the draft, its text and files.
      await discardBackendDraft(draft.draftId, () => {
        if (currentLocation.current?.key !== location.key || draft.draftId !== activeId) return;
        navigateAfterDraftDiscard(draft.draftId, navigate);
      });
    } catch (error) {
      setFailed({ draftId: draft.draftId, message: `Could not discard the draft: ${error instanceof Error ? error.message : String(error)}` });
    } finally { setDiscarding(undefined); }
  };
  const activeId = location.pathname === '/session/new' ? new URLSearchParams(location.search).get('draftId') || 'new'
    : location.pathname.startsWith('/session/') ? location.pathname.slice('/session/'.length) : null;
  const visible = drafts.filter((draft) => draft.draftId === activeId || !searchQuery.trim() ||
    fuzzyMatch(searchQuery.trim(), `${draft.title || ''} ${draft.directory} ${draft.remoteId || 'local'}`));
  if (!visible.length) return null;
  return <>
    {visible.map((draft) => {
      const title = draft.title || `New session ${useNewConversationDrafts.getState().drafts.findIndex((entry) => entry.draftId === draft.draftId) + 1}`;
      return <SidebarRow key={draft.draftId} data-testid="conversation-draft" active={draft.draftId === activeId} aria-label={title} title={title}
      flat className="session-sidebar-draft" aria-current={draft.draftId === activeId ? 'page' : undefined}
      onClick={() => navigate(newSessionPath(draft))}
      onMouseDown={(event) => { if (event.button === 1) event.preventDefault(); }}
      onAuxClick={(event) => {
        if (event.button !== 1) return;
        event.preventDefault();
        void discard(draft);
      }}>
      <span className="session-sidebar-item-body">
        <span className="session-sidebar-project"><StatusBadge status="done" compact draft seen />
          <span className="session-sidebar-project-path">{shortPath(draft.directory)}{draft.remoteId && draft.remoteId !== 'local' ? ` · ${draft.remoteId}` : ''}</span>
          {draft.createdAt && <span className="session-sidebar-time">{relativeTime(draft.createdAt).replace('just now', 'now').replace(' ago', '')}</span>}
        </span>
        <span className="session-sidebar-title">{title}</span>
        <span className="session-sidebar-git-slot" />
      </span>
      <span className="session-sidebar-meta">
        <span className="session-sidebar-actions">
        <ArchiveButton className="session-sidebar-archive-btn" label="Discard draft" disabled={discarding === draft.draftId} onClick={(event) => { event.stopPropagation(); void discard(draft); }} />
      </span></span>
      {failed?.draftId === draft.draftId && <span onClick={(event) => event.stopPropagation()}><InlineAlert compact retrying={discarding === draft.draftId} onRetry={() => void discard(draft)}>{failed.message}</InlineAlert></span>}
    </SidebarRow>;
    })}
  </>;
}
