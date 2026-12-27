import type { ReactNode } from 'react';
import type { PRLink } from '../../lib/prWorkflowApi';
import { useLinkedPRChecks } from '../../lib/useLinkedPRChecks';
import { Button, ButtonGroup } from '../Control';
import { PRStatusBadge } from '../PRStatusBadge';
import './ExpandableRow.css';

export function LinkedPRStatus({ link, busy = false, onMerge, children }: { link: PRLink; busy?: boolean; onMerge?: () => void; children?: ReactNode }) {
  const checks = useLinkedPRChecks(link);
  const ci = checks.loaded ? checks.state : undefined;
  return <><div className="oc-session-pr-statuses" aria-label={`PR #${link.number} status`}>
    <PRStatusBadge status={link.pr.status} ci={ci} checks={checks.checks} checksPending={checks.unresolved} checkError={checks.error} mergeable={link.pr.mergeable} verification="verified" showLabel showCheckLabel />
    {checks.loading && !checks.loaded && !checks.error && <span>Loading checks…</span>}
    <span className={`oc-session-pr-watch${link.watching ? ' watching' : ''}`}>{link.watching ? 'Watching' : 'Not watching'}</span>
  </div>
  <ButtonGroup label={`PR #${link.number} merge and fix`} className="oc-session-pr-feedback">
    {onMerge && link.pr.status === 'open' && link.pr.mergeable === true && !!link.pr.headSha && checks.loaded && !checks.error && checks.state === 'success' && <Button size="small" variant="accent" disabled={busy} onClick={onMerge}>Merge</Button>}
    {children}
  </ButtonGroup></>;
}
