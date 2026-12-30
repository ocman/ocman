import { useEffect, useEffectEvent, useRef, useState, type ReactNode } from 'react';
import { getCachedPRChecks, prChecksCacheKey } from '../lib/prChecksCache';
import type { PRLink } from '../lib/prWorkflowApi';
import type { PullRequestChecks as Summary } from '../lib/pullRequestsApi';
import type { CIState, PRChecks } from '../lib/upstreamApi';
import { useLinkedPRChecks } from '../lib/useLinkedPRChecks';
import { HoverPopover } from './HoverPopover';
import { CIChecks } from './upstream/CIChecks';
import styles from './PullRequestChecks.module.css';

const ORDER: Record<CIState, number> = { failure: 0, pending: 1, unknown: 2, success: 3 };

/** Shows a PR's status. Its checks are read only when someone hovers or selects it. */
export function PullRequestChecks({ link, summary, status, label, children }: { link: PRLink; summary?: Summary; status: string; label: string; children: ReactNode }) {
  if (!link.pr.headSha || summary?.total === 0) return children;
  return <HoverPopover className={styles.trigger} popoverClassName={styles.popover} triggerLabel={`${status}. Show checks for ${label}`} label={`Checks for ${label}`} trigger={children}>
    <CheckList link={link} summary={summary} />
  </HoverPopover>;
}

/** Whether a saved list, which only holds finished checks, disagrees with the row. */
const contradicts = ({ state, checks }: PRChecks, summary: Summary) => state !== summary.state || checks.length !== summary.total
  || summary.done !== summary.total || checks.filter((check) => check.state === 'failure').length !== summary.failing;

function CheckList({ link, summary }: { link: PRLink; summary?: Summary }) {
  // Checks can be rerun or added on the same commit, so reread a list saved
  // before this summary. A list read after it can differ too: GitHub's counts
  // sometimes leave out a check.
  const outdated = () => {
    const saved = getCachedPRChecks(prChecksCacheKey(link.remote.host, link.remote.repo, link.pr.headSha ?? ''));
    return !!saved && !!summary && contradicts(saved, summary);
  };
  const [outdatedOnOpen] = useState(outdated);
  const checks = useLinkedPRChecks(link, true, outdatedOnOpen);
  const signature = summary && Object.values(summary).join();
  const seen = useRef(signature);
  const changed = useRef(false);
  const compare = useEffectEvent(() => {
    // Remember every change: the counts can return to where they started.
    if (seen.current !== signature) changed.current = true;
    seen.current = signature;
    // A read already running may predate the change, so judge its result.
    if (checks.loading || !changed.current) return;
    changed.current = false;
    if (outdated()) checks.retry?.();
  });
  useEffect(() => compare(), [signature, checks.loading]);
  const sorted = checks.checks.toSorted((a, b) => ORDER[a.state] - ORDER[b.state]);
  return <CIChecks checks={{ ...checks, checks: sorted }} prNumber={link.number} />;
}
