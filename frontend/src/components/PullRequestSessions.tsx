import { useEffect, useId, useRef, useState, type CSSProperties } from 'react';
import { Link } from 'react-router-dom';
import { cleanTitle, shortPath } from '../lib/format';
import type { PullRequestSession as LinkedSession } from '../lib/pullRequestsApi';
import { Button } from './Control';
import { HostBadge } from './HostBadge';
import { Popover } from './Popover';
import { TOOLTIP_DELAY_MS } from './Tooltip';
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
  const trigger = useRef<HTMLButtonElement>(null);
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  const id = useId();
  const [position, setPosition] = useState<CSSProperties | null>(null);
  // A click keeps the list open after the pointer leaves.
  const [pinned, setPinned] = useState(false);
  const open = position !== null;

  const cancelTimer = () => clearTimeout(timer.current);
  const close = () => { cancelTimer(); setPosition(null); setPinned(false); };
  const show = () => {
    cancelTimer();
    const rect = trigger.current?.getBoundingClientRect();
    if (!rect) return;
    const left = Math.max(12, Math.min(rect.left, window.innerWidth - 352));
    const below = window.innerHeight - rect.bottom;
    // Open towards the side with more room, and scroll within it.
    setPosition(below >= rect.top
      ? { left, top: rect.bottom + 4, maxHeight: below - 16 }
      : { left, bottom: window.innerHeight - rect.top + 4, maxHeight: rect.top - 16 });
  };
  const enter = () => { cancelTimer(); if (!open) timer.current = setTimeout(show, TOOLTIP_DELAY_MS); };
  const leave = () => { cancelTimer(); if (!pinned) timer.current = setTimeout(close, 150); };
  useEffect(() => () => clearTimeout(timer.current), []);
  useEffect(() => {
    if (!open) return;
    // The list is fixed to the viewport, so it cannot follow a scrolling row.
    const onScroll = (event: Event) => {
      if (document.getElementById(id)?.contains(event.target as Node)) return;
      setPosition(null);
      setPinned(false);
    };
    document.addEventListener('scroll', onScroll, true);
    return () => document.removeEventListener('scroll', onScroll, true);
  }, [open, id]);

  return <>
    <Button ref={trigger} variant="link" size="small" className={`${styles.trigger}${iconOnly ? ` ${styles.iconOnly}` : ''}`}
      aria-label={`${sessions.length} sessions for ${label}`} aria-haspopup="dialog" aria-expanded={open} aria-controls={open ? id : undefined}
      onMouseEnter={enter} onMouseLeave={leave}
      onClick={() => { if (pinned) close(); else { show(); setPinned(true); } }}>
      <i className="bi bi-chat-left-text" aria-hidden="true" />{!iconOnly && `${sessions.length} sessions`}<i className="bi bi-chevron-down" aria-hidden="true" />
    </Button>
    <Popover open={open} onClose={close} triggerRef={trigger} id={id} label={`Sessions for ${label}`} className={styles.popover} style={position ?? undefined} autoFocus={pinned}>
      <ul className={styles.list} onMouseEnter={cancelTimer} onMouseLeave={leave}>
        {sessions.map((session) => <li key={`${session.platform}:${session.sessionId}`}>
          <Link to={sessionTo(session)} onClick={close}>
            <span>{sessionTitle(session)}</span>
            <small>{shortPath(session.directory)}<HostBadge remoteId={session.remoteId} remoteName={session.remoteName} /></small>
          </Link>
        </li>)}
      </ul>
    </Popover>
  </>;
}
