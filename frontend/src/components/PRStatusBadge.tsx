import { prBadgeState, type PRBadgeInput } from '../lib/prBadgeState';
import type { Check, CIState } from '../lib/upstreamApi';
import { CI_LABEL } from '../lib/usePRChecks';
import styles from './PRStatusBadge.module.css';

const STATUS = {
  open: { label: 'Open', icon: 'bi-circle' },
  draft: { label: 'Draft', icon: 'bi-pencil' },
  merged: { label: 'Merged', icon: 'bi-git' },
  closed: { label: 'Closed', icon: 'bi-x-circle' },
} as const;

const VERIFICATION_LABEL = { verified: undefined, 'status-unverified': 'Last known', 'checks-unverified': 'Checks unverified' } as const;

function checkLabel(state: CIState | undefined, ci?: CIState, checks?: readonly Check[]) {
  const failed = ci === 'failure' || checks?.some(check => check.state === 'failure') === true;
  return state === 'pending' && failed ? `${CI_LABEL.pending}, ${CI_LABEL.failure}` : state && CI_LABEL[state];
}

export function PRStatusBadge({ status, ci, checks, checksPending = false, checkError, mergeable, approved, verification, showLabel = false, showCheckLabel = false, inline = false }: PRBadgeInput & {
  checkError?: boolean;
  mergeable?: boolean | null;
  approved?: boolean | null;
  // Omit when the badge never displays a verification marker.
  verification?: keyof typeof VERIFICATION_LABEL;
  showLabel?: boolean;
  showCheckLabel?: boolean;
  inline?: boolean;
}) {
  const { active, state, alert, tone } = prBadgeState({ status, ci, checks, checksPending }, verification === 'status-unverified');
  const ciLabel = checkLabel(alert ?? (showLabel ? state : undefined), ci, checks);
  const blocked = active && mergeable === false;
  const checkNotice = checkError ? ci ? 'Check refresh failed' : 'Could not load checks' : undefined;
  const visibleChecks = showCheckLabel ? [ciLabel, checkNotice].filter(Boolean).join(' · ') : checkNotice;
  const { label, icon } = STATUS[status];
  const glyph = status !== 'open' ? icon : alert === 'pending' ? 'bi-circle-half' : alert === 'failure' ? 'bi-x-circle' : icon;
  const flag = verification && VERIFICATION_LABEL[verification];
  const description = `PR status: ${[label, flag, active && checksPending && 'Loading checks', ciLabel, checkNotice, blocked && 'Not mergeable', approved === true && 'Approved'].filter(Boolean).join(', ')}`;
  return <span className={inline ? styles.inline : styles.badge} role="img" title={description} aria-label={description}
    data-pr-tone={tone} data-reserve-marker={verification !== undefined || undefined}>
    <span className={styles.glyph} data-slashed={blocked || undefined} aria-hidden="true">
      <i className={`bi ${glyph}`} />
      {approved === true && <svg className={styles.approval} viewBox="0 0 12 12" aria-hidden="true">
        <path d="m2 6 3 3 5-6" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" />
      </svg>}
    </span>
    {showLabel && <span className={styles.label}>{label}</span>}
    {visibleChecks && <span className={styles.checkLabel}><span aria-hidden="true">· </span>{visibleChecks}</span>}
    {flag && <span className={styles.unverified} aria-hidden="true">?</span>}
  </span>;
}
