import type { MouseEventHandler } from 'react';
import { Button } from '../../components/Control';
import { InlineAlert } from '../../components/InlineAlert';
import styles from './SessionStatusViews.module.css';

export function SessionLoadError({ message, onRetry }: { message: string; onRetry: () => void }) {
  return <div className={styles.spacing} data-testid="error-banner"><InlineAlert onRetry={onRetry}>{message}</InlineAlert></div>;
}

export function SessionEmptyDetail({ onOpenSidebar }: { onOpenSidebar?: MouseEventHandler<HTMLButtonElement> }) {
  return (
    <div className={styles.emptyDetail}>
      <section aria-label="Start a session" className={onOpenSidebar ? styles.narrowHint : styles.sidebarHint}>
        {!onOpenSidebar && (
          <svg className={styles.trail} viewBox="0 0 124 48" aria-hidden="true" data-testid="new-session-arrow">
            <path d="M118 42C84 45 71 21 9 24" strokeDasharray="3 6" />
            <path d="m19 17-10 7 10 7" />
          </svg>
        )}
        <div className={styles.hintCopy}>
          <svg className={styles.bubble} viewBox="0 0 102 74" aria-hidden="true">
            <path d="M18 15h65v38H47l-15 12 1-12H18Z" fill="var(--surface0)" stroke="var(--accent)" strokeWidth="2" />
            <path d="M33 31h9v12h-9zm19 0h9v12h-9z" fill="var(--accent)" />
            <path d="M33 33h3v7h-3zm19 0h3v7h-3z" fill="var(--mantle)" />
            <path d="M1 25h10M6 17v16M90 13h8m-4-4v8m-13 46h8m-4-4v8" stroke="var(--accent3)" strokeWidth="1.5" />
          </svg>
          <h2>Psst… over here.</h2>
          <p>Pick <strong>New session</strong> in the sidebar.<br />I'll keep this spot warm.</p>
          {onOpenSidebar && <Button type="button" onClick={onOpenSidebar}>Open sidebar</Button>}
        </div>
      </section>
    </div>
  );
}
