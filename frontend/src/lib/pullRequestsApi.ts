import { fetchJSON, postJSON, queryString } from './api.requests';
import type { PRLink } from './prWorkflowApi';
import type { CIState, PR, Upstream } from './upstreamApi';

export interface PullRequestSession {
  platform: string; sessionId: string; title: string; directory: string;
  remoteId: string; remoteName?: string; watching: boolean;
  /** False while the session's machine is disconnected. */
  reachable: boolean;
}
/** Counts only: the checks themselves take extra forge requests, so they load on demand. */
export interface PullRequestChecks { state: CIState; failing: number; total: number; done: number }
/** One unfinished PR with every session linked to it. */
export interface PullRequestRow {
  remote: Upstream; number: number; pr: PR;
  /** Absent until the checks of the current head have been read. */
  checks?: PullRequestChecks;
  sessions: PullRequestSession[];
  /** Decided by the hub when the list was read, so agents see the same groups. */
  nextStep: NextStep;
}
export interface PullRequestsResponse {
  pullRequests: PullRequestRow[];
  unavailableMachines: string[];
  /** Outdated rows are being reread; an ocman.pr.metadata event follows. */
  refreshing: boolean;
}

export type PullRequestStatsDay = {
  date: string;
  open: number;
  draft: number;
  merged: number;
  closed: number;
  additions: number;
  deletions: number;
};

/** Linked PRs counted once each, on the hub-local day they were created or,
 * if later, the day their earliest linked session started. */
export type PullRequestStats = {
  daily: PullRequestStatsDay[];
  /** Linked PRs left out because their creation date is unknown. */
  undated: number;
  /** Counted PRs whose line counts are unknown. */
  unsized: number;
  /** Connected machines whose links could not be read. */
  unavailableMachines: number;
};

/** Both dates are inclusive. Without a range the stats cover all time. */
export type PullRequestStatsQuery = { dir?: string; range?: { from: string; to: string } };

export const pullRequestsApi = {
  stats: ({ dir, range }: PullRequestStatsQuery, signal?: AbortSignal) =>
    fetchJSON<PullRequestStats>(`/api/analytics/pull-requests${queryString({ ...range, dir })}`, signal),
  list: (signal?: AbortSignal, refresh = false) => fetchJSON<PullRequestsResponse>(`/api/pull-requests${refresh ? '?refresh=true' : ''}`, signal),
  /** Removes the PR from every session. Names the connected machines that did not confirm it. */
  unlink: ({ remote: { host, type, repo }, number }: PullRequestRow) => postJSON<{ failedMachines: string[] }>('/api/pull-requests/unlink', { remote: { host, type, repo }, number }),
};

export const pullRequestKey = (row: PullRequestRow) => `${row.remote.host}/${row.remote.repo}#${row.number}`;

/** Forge-qualified, so equal paths on different forges stay apart. GitHub ignores case. */
export const repositoryKey = ({ remote }: PullRequestRow) => `${remote.host}/${remote.type === 'github' ? remote.repo.toLowerCase() : remote.repo}`;

/** The link of one of the row's sessions, for the shared linked-PR state. */
export const pullRequestLink = (row: PullRequestRow, session: PullRequestSession): PRLink => ({
  platform: session.platform, sessionId: session.sessionId, remoteId: session.remoteId, directory: session.directory,
  remote: row.remote, number: row.number, pr: row.pr, watching: session.watching,
});

/** Labels are repeated in internal/prworkflow/tools_overview.go; its test compares them. */
export type NextStep = 'needs' | 'ready' | 'waiting' | 'stale';
export const NEXT_STEPS: { id: NextStep; label: string; hint: string; icon: string }[] = [
  { id: 'needs', label: 'Needs you', hint: 'Failing checks or merge conflicts', icon: 'bi-exclamation-circle' },
  { id: 'ready', label: 'Ready to merge', hint: 'Checks passed and no conflicts', icon: 'bi-check-circle' },
  { id: 'waiting', label: 'Waiting', hint: 'Checks running, drafts or no check result', icon: 'bi-hourglass-split' },
  { id: 'stale', label: 'Stale', hint: 'No activity for two weeks', icon: 'bi-moon' },
];

export interface PullRequestStatus { tone: 'bad' | 'good' | 'busy' | 'quiet'; label: string; detail?: string }

/** What decides the next step first, then what else is known. */
export function pullRequestStatus({ pr, checks }: PullRequestRow, refreshing: boolean): PullRequestStatus {
  const draft = pr.status === 'draft' && 'Draft';
  const join = (...parts: (string | false | undefined)[]) => parts.filter(Boolean).join(' · ') || undefined;
  const failing = checks?.state === 'failure' && `${checks.failing} ${checks.failing === 1 ? 'check' : 'checks'} failing`;
  if (pr.mergeable === false) return { tone: 'bad', label: 'Merge conflict', detail: join(failing, draft) };
  if (failing) return { tone: 'bad', label: failing, detail: join(draft) };
  if (checks?.state === 'pending') return { tone: 'busy', label: 'Checks running', detail: join(`${checks.done} of ${checks.total} done`, draft) };
  const result = !checks ? refreshing ? 'Loading checks…' : 'Checks unavailable' : checks.state === 'success' ? 'Checks passed' : checks.total === 0 ? 'No checks' : 'Check result unknown';
  if (draft) return { tone: 'quiet', label: draft, detail: result };
  if (checks?.state !== 'success') return { tone: 'quiet', label: result };
  return { tone: 'good', label: result, detail: pr.mergeable === true ? undefined : 'Merge status unknown' };
}
