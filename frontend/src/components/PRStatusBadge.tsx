import type { Check, CIState, PR } from '../lib/upstreamApi';
import { CI_LABEL } from '../lib/usePRChecks';
import styles from './PRStatusBadge.module.css';

const STATUS = {
  open: { label: 'Open', icon: 'bi-circle' },
  draft: { label: 'Draft', icon: 'bi-pencil' },
  merged: { label: 'Merged', icon: 'bi-git' },
  closed: { label: 'Closed', icon: 'bi-x-circle' },
} as const;

const VERIFICATION_LABEL = { verified: undefined, 'status-unverified': 'Last known', 'checks-unverified': 'Checks unverified' } as const;

function badgeChecks(active: boolean, showLabel: boolean, ci?: CIState, checks?: readonly Check[]) {
  // The forge rolls up to failure as soon as any check fails, even while others run.
  const state = ci === 'failure' && checks?.some(check => check.state === 'pending') ? 'pending' : ci;
  const failed = ci === 'failure' || checks?.some(check => check.state === 'failure') === true;
  const alert = active && (state === 'pending' || state === 'failure') ? state : undefined;
  const described = alert ?? (showLabel ? state : undefined);
  const ciLabel = described === 'pending' && failed ? `${CI_LABEL.pending}, ${CI_LABEL.failure}` : described && CI_LABEL[described];
  return { alert, ciLabel };
}

export function PRStatusBadge({ status, ci, checks, checksPending = false, checkError, mergeable, approved, verification, showLabel = false, showCheckLabel = false, inline = false }: {
  status: PR['status'];
  ci?: CIState;
  checks?: readonly Check[];
  // The first check result is still outstanding, so a green tone would be a guess.
  checksPending?: boolean;
  checkError?: boolean;
  mergeable?: boolean | null;
  approved?: boolean | null;
  // Omit when the badge never displays a verification marker.
  verification?: keyof typeof VERIFICATION_LABEL;
  showLabel?: boolean;
  showCheckLabel?: boolean;
  inline?: boolean;
}) {
  const active = status === 'open' || status === 'draft';
  const { alert, ciLabel } = badgeChecks(active, showLabel, ci, checks);
  const blocked = active && mergeable === false;
  const checkNotice = checkError ? ci ? 'Check refresh failed' : 'Could not load checks' : undefined;
  const visibleChecks = showCheckLabel ? [ciLabel, checkNotice].filter(Boolean).join(' · ') : checkNotice;
  // Only merged and closed are safe to color before the live state is known.
  const unsure = active && (checksPending || verification === 'status-unverified');
  const { label, icon } = STATUS[status];
  const glyph = status !== 'open' ? icon : alert === 'pending' ? 'bi-circle-half' : alert === 'failure' ? 'bi-x-circle' : icon;
  const flag = verification && VERIFICATION_LABEL[verification];
  const description = `PR status: ${[label, flag, active && checksPending && 'Loading checks', ciLabel, checkNotice, blocked && 'Not mergeable', approved === true && 'Approved'].filter(Boolean).join(', ')}`;
  return <span className={inline ? styles.inline : styles.badge} role="img" title={description} aria-label={description}
    data-pr-tone={unsure ? 'unverified' : alert ?? status} data-reserve-marker={verification !== undefined || undefined}>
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
