import type { Check, CIState, PR } from '../lib/upstreamApi';
import { CI_LABEL } from '../lib/usePRChecks';
import styles from './PRStatusBadge.module.css';

const STATUS = {
  open: { label: 'Open', icon: 'bi-circle' },
  draft: { label: 'Draft', icon: 'bi-pencil' },
  merged: { label: 'Merged', icon: 'bi-git' },
  closed: { label: 'Closed', icon: 'bi-x-circle' },
} as const;

function badgeChecks(ci?: CIState, checks?: readonly Check[]) {
  // The forge rolls up to failure as soon as any check fails, even while others run.
  const alert = ci === 'failure' && checks?.some(check => check.state === 'pending') ? 'pending' : ci;
  const failed = ci === 'failure' || checks?.some(check => check.state === 'failure') === true;
  return { alert: alert === 'pending' || alert === 'failure' ? alert : undefined, failed };
}

export function PRStatusBadge({ status, ci, checks, mergeable, approved, showLabel = false, inline = false }: {
  status: PR['status'];
  ci?: CIState;
  checks?: readonly Check[];
  mergeable?: boolean | null;
  approved?: boolean | null;
  showLabel?: boolean;
  inline?: boolean;
}) {
  const active = status === 'open' || status === 'draft';
  const { alert, failed } = active ? badgeChecks(ci, checks) : badgeChecks();
  const blocked = active && mergeable === false;
  const checkState = alert ?? (active && showLabel ? ci : undefined);
  const ciLabel = alert === 'pending' && failed ? `${CI_LABEL.pending}, ${CI_LABEL.failure}` : checkState && CI_LABEL[checkState];
  const { label, icon } = STATUS[status];
  const glyph = status !== 'open' ? icon : alert === 'pending' ? 'bi-circle-half' : alert === 'failure' ? 'bi-x-circle' : icon;
  const description = `PR status: ${[label, ciLabel, blocked && 'Not mergeable', approved === true && 'Approved'].filter(Boolean).join(', ')}`;
  return <span className={inline ? styles.inline : styles.badge} role="img" title={description} aria-label={description}
    data-pr-tone={alert ?? status}>
    <span className={styles.glyph} data-slashed={blocked || undefined} aria-hidden="true">
      <i className={`bi ${glyph}`} />
      {approved === true && <svg className={styles.approval} viewBox="0 0 12 12" aria-hidden="true">
        <path d="m2 6 3 3 5-6" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" />
      </svg>}
    </span>
    {showLabel && <span className={styles.label}>{label}</span>}
  </span>;
}
