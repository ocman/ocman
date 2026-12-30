import { skipToken, useQuery, type QueryClient } from '@tanstack/react-query';
import { queryClient } from './queryClient';
import type { Issue, PR } from './upstreamApi';

type Kind = 'pr' | 'issue';
type Identity = Pick<PR, 'host' | 'repo' | 'number'>;
export type ForgeStatus = Pick<PR, 'status' | 'updatedAt' | 'headSha' | 'mergeable'>;
type Observation = ForgeStatus & { read: number };

let order = 0;
export const beginForgeStatusRead = () => ++order;

export function forgeStatusKey(kind: Kind, owner: string, { host, repo, number }: Identity) {
  host = host.toLowerCase();
  return ['forge-item-status', kind, owner, host, host === 'github.com' ? repo.toLowerCase() : repo, number] as const;
}

function compareStatus(next: ForgeStatus, previous: ForgeStatus) {
  if (next.status !== previous.status) {
    if (next.status === 'merged') return 1;
    if (previous.status === 'merged') return -1;
  }
  return Date.parse(next.updatedAt) - Date.parse(previous.updatedAt) || 0;
}

export function publishForgeStatus(client: QueryClient, kind: Kind, owner: string, item: Identity & ForgeStatus, read: number) {
  const { status, updatedAt, headSha, mergeable } = item;
  const next = { status, updatedAt, headSha, mergeable, read };
  client.setQueryData<Observation>(forgeStatusKey(kind, owner, item), previous => {
    if (!previous) return next;
    const comparison = compareStatus(next, previous);
    return comparison > 0 || (comparison === 0 && read >= previous.read) ? next : undefined;
  });
}

export function useForgeStatus(kind: Kind, owner: string, item: Identity | undefined) {
  return useQuery<Observation>({
    queryKey: item ? forgeStatusKey(kind, owner, item) : ['forge-item-status', kind, owner],
    queryFn: skipToken,
    subscribed: !!item,
  }, queryClient).data;
}

const mergedKey = ['linked-pr-merged'];
const mergeIdentity = (item: Identity) => JSON.stringify(forgeStatusKey('pr', '', item));

/**
 * Record a merge confirmed through a linked PR. It may finish after the view
 * unmounts, so retain the identity, but no owner metadata, for this
 * dashboard's lifetime.
 */
export function publishConfirmedMerge(client: QueryClient, item: Identity) {
  const identity = mergeIdentity(item);
  client.setQueryDefaults(mergedKey, { gcTime: Infinity });
  client.setQueryData<ReadonlySet<string>>(mergedKey, old => old?.has(identity) ? undefined : new Set([...(old ?? []), identity]));
}

/** A confirmed merge is terminal across owners, without sharing their metadata. */
export function useConfirmedMerges(client: QueryClient, items: (Identity | undefined)[]) {
  const { data: merged } = useQuery<ReadonlySet<string>>({ queryKey: mergedKey, queryFn: skipToken, gcTime: Infinity }, client);
  return items.map(item => !!item && !!merged?.has(mergeIdentity(item)));
}

/** A forge PR snapshot with the newest status any view has read for it. */
export function useCurrentForgePR(owner: string, snapshot: PR): PR {
  const pr = applyForgePRStatus(snapshot, useForgeStatus('pr', owner, snapshot));
  const [merged] = useConfirmedMerges(queryClient, [snapshot]);
  return merged ? { ...pr, status: 'merged', mergeable: undefined } : pr;
}

export function applyForgePRStatus(pr: PR, current?: ForgeStatus): PR;
export function applyForgePRStatus(pr: ForgeStatus, current?: ForgeStatus): ForgeStatus;
export function applyForgePRStatus(pr: ForgeStatus, current?: ForgeStatus): ForgeStatus {
  if (!current || compareStatus(current, pr) < 0) return pr;
  const headSha = current.headSha ?? pr.headSha;
  const sameRevision = headSha === pr.headSha && current.status === pr.status;
  return {
    ...pr,
    status: current.status,
    updatedAt: current.updatedAt || pr.updatedAt,
    headSha,
    mergeable: current.mergeable === undefined && sameRevision ? pr.mergeable : current.mergeable,
  };
}

export function applyForgeIssueStatus(issue: Issue, current?: ForgeStatus): Issue {
  if (!current || (current.status !== 'open' && current.status !== 'closed') || compareStatus(current, issue) < 0) return issue;
  return { ...issue, status: current.status, updatedAt: current.updatedAt || issue.updatedAt };
}
