import { useState } from 'react';
import type { MouseEvent } from 'react';
import { Button } from '../../components/Control';
import { lazyComponent } from '../../components/lazyComponent';
import { ShareLinkModal } from '../../components/ShareExportMenu';
import { SessionActionsMenu, type SessionActionsMenuProps } from './SessionActionsMenu';
import styles from './SessionActionBar.module.css';

const ExploreModal = lazyComponent(() => import('../../components/ExploreModal').then(m => m.ExploreModal), 'Loading files…');

type SessionActionBarProps = (SessionActionsMenuProps | { sessionId?: never }) & {
  directory?: string;
  remoteId?: string;
  inert?: boolean;
};

export function SessionActionBar({ directory, remoteId = 'local', inert, ...menuProps }: SessionActionBarProps) {
  const [dialog, setDialog] = useState<'explore' | 'share' | null>(null);
  const closeDialog = () => setDialog(null);
  const openDialog = (event: MouseEvent<HTMLButtonElement>, next: 'explore' | 'share') => {
    // Safari doesn't focus buttons on click; Modal restores the focused opener.
    event.currentTarget.focus({ preventScroll: true });
    setDialog(next);
  };
  return (
    <>
      <div className={styles.bar} data-conversation-actions="" role="group" aria-label="Conversation actions" inert={inert}>
        <div className={styles.buttons} data-testid="conversation-action-buttons">
          {directory && <Button type="button" size="small" className={styles.action} aria-haspopup="dialog" onClick={(event) => openDialog(event, 'explore')}>
            <i className="bi bi-folder2-open" aria-hidden="true" /> Explore
          </Button>}
          {menuProps.sessionId !== undefined && <>
            <Button type="button" size="small" className={styles.action} aria-haspopup="dialog" onClick={(event) => openDialog(event, 'share')}>
              <i className="bi bi-share" aria-hidden="true" /> Share
            </Button>
            <SessionActionsMenu {...menuProps} triggerClassName={styles.action} />
          </>}
        </div>
      </div>
      {directory && dialog === 'explore' && <ExploreModal
        key={JSON.stringify([remoteId, directory])}
        dir={directory}
        remoteId={remoteId}
        onClose={closeDialog}
      />}
      {menuProps.sessionId !== undefined && dialog === 'share' && <ShareLinkModal sessionId={menuProps.sessionId} onClose={closeDialog} />}
    </>
  );
}
