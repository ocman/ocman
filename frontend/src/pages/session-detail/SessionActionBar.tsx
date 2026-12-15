import { useState } from 'react';
import type { MouseEvent } from 'react';
import { Button } from '../../components/Control';
import { ErrorBoundary } from '../../components/ErrorBoundary';
import { lazyComponent } from '../../components/lazyComponent';
import { Modal } from '../../components/Modal';
import { ModalHeader } from '../../components/ModalHeader';
import { ShareLinkModal } from '../../components/ShareExportMenu';
import { SessionActionsMenu, type SessionActionsMenuProps } from './SessionActionsMenu';
import styles from './SessionActionBar.module.css';
import { PlatformSwitch } from './PlatformSwitch';

const ExploreModal = lazyComponent(() => import('../../components/ExploreModal').then(m => m.ExploreModal), 'Loading files…');

type SessionActionBarProps = (SessionActionsMenuProps | { sessionId?: never }) & {
  directory?: string;
  remoteId?: string;
  inert?: boolean;
  switchPlatform?: React.ComponentProps<typeof PlatformSwitch>;
};

export function SessionActionBar({ directory, remoteId = 'local', inert, switchPlatform, ...menuProps }: SessionActionBarProps) {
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
          {switchPlatform && <PlatformSwitch {...switchPlatform} />}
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
      {directory && dialog === 'explore' && <ErrorBoundary name="session:explore"
        key={JSON.stringify([remoteId, directory])}
        fallback={<Modal label="Explore unavailable" onClose={closeDialog}>
          <ModalHeader title="Explore unavailable" description="Refresh the page to try loading Explore again." closeLabel="Close Explore" onClose={closeDialog} />
        </Modal>}
      >
        <ExploreModal dir={directory} remoteId={remoteId} onClose={closeDialog} />
      </ErrorBoundary>}
      {menuProps.sessionId !== undefined && dialog === 'share' && <ShareLinkModal sessionId={menuProps.sessionId} onClose={closeDialog} />}
    </>
  );
}
