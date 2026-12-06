import type { CIState, PR } from '../lib/upstreamApi';
import { CI_LABEL } from '../lib/usePRChecks';
import styles from './PRStatusBadge.module.css';

const STATUS = {
  open: { label: 'Open', icon: 'bi-circle' },
  draft: { label: 'Draft', icon: 'bi-pencil' },
  merged: { label: 'Merged', icon: 'bi-git' },
  closed: { label: 'Closed', icon: 'bi-x-circle' },
} as const;

export function PRStatusBadge({ status, ci, mergeable, showLabel = false, inline = false }: {
  status: PR['status'];
  ci?: CIState;
  mergeable?: boolean | null;
  showLabel?: boolean;
  inline?: boolean;
}) {
  const active = status === 'open' || status === 'draft';
  const blocked = active && (status === 'draft' || mergeable === false);
  const alert = active && (ci === 'pending' || ci === 'failure') ? ci : undefined;
  const { label, icon } = STATUS[status];
  const description = `PR status: ${label}${alert ? `, ${CI_LABEL[alert]}` : ''}${blocked ? ', Not mergeable' : ''}`;
  return <span className={inline ? styles.inline : styles.badge} role="img" title={description} aria-label={description}
    data-pr-tone={alert ?? status}>
    <span className={styles.glyph} data-blocked={blocked || undefined} aria-hidden="true">
      <i className={`bi ${alert === 'pending' ? 'bi-circle-half' : alert === 'failure' ? 'bi-x-circle' : icon}`} />
    </span>
    {showLabel && <span className={styles.label}>{label}</span>}
  </span>;
}
