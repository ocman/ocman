import { useState, type ReactNode } from 'react';
import { getCachedPRChecks, prChecksCacheKey } from '../lib/prChecksCache';
import type { PRLink } from '../lib/prWorkflowApi';
import type { PullRequestChecks as Summary } from '../lib/pullRequestsApi';
import type { CIState } from '../lib/upstreamApi';
import { useLinkedPRChecks } from '../lib/useLinkedPRChecks';
import { HoverPopover } from './HoverPopover';
import { CIChecks } from './upstream/CIChecks';
import styles from './PullRequestChecks.module.css';

const ORDER: Record<CIState, number> = { failure: 0, pending: 1, unknown: 2, success: 3 };

/** Shows a PR's status. Its checks are read only when someone hovers or selects it. */
export function PullRequestChecks({ link, summary, status, label, children }: { link: PRLink; summary?: Summary; status: string; label: string; children: ReactNode }) {
  if (!link.pr.headSha || summary?.total === 0) return children;
  return <HoverPopover className={styles.trigger} popoverClassName={styles.popover} triggerLabel={`${status}. Show checks for ${label}`} label={`Checks for ${label}`} trigger={children}>
    {/* A new summary remounts the list, which compares the two again. */}
    <CheckList key={summary && Object.values(summary).join()} link={link} summary={summary} />
  </HoverPopover>;
}

function CheckList({ link, summary }: { link: PRLink; summary?: Summary }) {
  // Checks can be rerun on the same commit, so reread a saved list that contradicts the row.
  const [outdated] = useState(() => {
    const cached = getCachedPRChecks(prChecksCacheKey(link.remote.host, link.remote.repo, link.pr.headSha ?? ''));
    // Only settled lists are saved, so all of their checks are done.
    return !!cached && !!summary && (cached.state !== summary.state || cached.checks.length !== summary.total || summary.done !== summary.total
      || cached.checks.filter(({ state }) => state === 'failure').length !== summary.failing);
  });
  const checks = useLinkedPRChecks(link, true, outdated);
  const sorted = checks.checks.toSorted((a, b) => ORDER[a.state] - ORDER[b.state]);
  return <CIChecks checks={{ ...checks, checks: sorted }} prNumber={link.number} />;
}
