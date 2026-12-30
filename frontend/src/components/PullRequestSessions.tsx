import { Link } from 'react-router-dom';
import { cleanTitle, shortPath } from '../lib/format';
import type { PullRequestSession as LinkedSession } from '../lib/pullRequestsApi';
import { HostBadge } from './HostBadge';
import { HoverPopover } from './HoverPopover';
import styles from './PullRequestSessions.module.css';

/** The machine is left out where every session shares the list's machine. */
type PullRequestSession = Pick<LinkedSession, 'platform' | 'sessionId' | 'title' | 'directory'> & Partial<Pick<LinkedSession, 'remoteId' | 'remoteName'>>;

const sessionTitle = (session: PullRequestSession) => cleanTitle(session.title) || 'Untitled session';
const sessionTo = ({ sessionId, platform }: PullRequestSession) => `/session/${encodeURIComponent(sessionId)}?platform=${encodeURIComponent(platform)}`;

/** The session's name, or a count that lists every session on hover or click. */
export function PullRequestSessions({ sessions, label }: { sessions: PullRequestSession[]; label: string }) {
  if (sessions.length === 1) {
    const title = sessionTitle(sessions[0]);
    return <Link className={styles.single} to={sessionTo(sessions[0])} title={title}><i className="bi bi-chat-left-text" aria-hidden="true" /><span>{title}</span></Link>;
  }
  return <SessionList sessions={sessions} label={label} />;
}

/** A trigger that lists every session on hover or click. `iconOnly` drops the count for tight rows. */
export function SessionList({ sessions, label, iconOnly = false }: { sessions: PullRequestSession[]; label: string; iconOnly?: boolean }) {
  return <HoverPopover className={`${styles.trigger}${iconOnly ? ` ${styles.iconOnly}` : ''}`} popoverClassName={styles.popover}
    triggerLabel={`${sessions.length} sessions for ${label}`} label={`Sessions for ${label}`}
    trigger={<><i className="bi bi-chat-left-text" aria-hidden="true" />{!iconOnly && `${sessions.length} sessions`}<i className="bi bi-chevron-down" aria-hidden="true" /></>}>
    <ul className={styles.list}>
      {sessions.map((session) => <li key={`${session.platform}:${session.sessionId}`}>
        <Link to={sessionTo(session)}>
          <span>{sessionTitle(session)}</span>
          <small>{shortPath(session.directory)}<HostBadge remoteId={session.remoteId} remoteName={session.remoteName} /></small>
        </Link>
      </li>)}
    </ul>
  </HoverPopover>;
}
