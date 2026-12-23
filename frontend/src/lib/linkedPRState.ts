import { skipToken, useQueries, useQuery, type QueryClient } from '@tanstack/react-query';
import { applyForgePRStatus, beginForgeStatusRead, forgeStatusKey, publishForgeStatus, type ForgeStatus } from './forgeItemStatus';
import type { PRLink } from './prWorkflowApi';

const key = (link: PRLink) => ['linked-pr', link.remoteId, link.remote.host, link.remote.repo, link.number];
const mergeIdentity = ({ remote: { host, repo }, number }: PRLink) =>
  JSON.stringify([host, host === 'github.com' ? repo.toLowerCase() : repo, number]);
const mergedKey = ['linked-pr-merged'];
interface Snapshot { order: number; pr: PRLink['pr'] }

function isNewer(next: Snapshot, old: Snapshot) {
  if (next.pr.status !== old.pr.status) {
    if (next.pr.status === 'merged') return true;
    if (old.pr.status === 'merged') return false;
  }
  const delta = Date.parse(next.pr.updatedAt) - Date.parse(old.pr.updatedAt);
  return delta ? delta > 0 : next.order > old.order;
}

// Keep metadata owner-scoped. A confirmed merge is terminal across owners.
export function beginLinkedPRRead(client: QueryClient) {
  const read = beginForgeStatusRead();
  return (links: PRLink[]) => {
    for (const link of links) {
      if (link.metadataUnavailable || link.stale) continue;
      const next = { order: read, pr: link.pr };
      client.setQueryData<Snapshot>(key(link), old => !old || isNewer(next, old) ? next : undefined);
      publishForgeStatus(client, 'pr', link.remoteId, { ...link.pr, ...link.remote, number: link.number }, read);
      if (link.pr.status === 'merged') {
        const identity = mergeIdentity(link);
        // The merge may finish after the view unmounts. Retain only terminal
        // identities for this dashboard's lifetime, not the owner metadata.
        client.setQueryDefaults(mergedKey, { gcTime: Infinity });
        client.setQueryData<ReadonlySet<string>>(mergedKey, old => old?.has(identity) ? undefined : new Set([...(old ?? []), identity]));
      }
    }
  };
}

/** A confirmed merge is terminal across owners, without sharing their metadata. */
export function useConfirmedPRMerges(links: PRLink[]) {
  const { data: merged } = useQuery<ReadonlySet<string>>({ queryKey: mergedKey, queryFn: skipToken, gcTime: Infinity });
  return links.map(link => merged?.has(mergeIdentity(link)) ?? false);
}

export function useLinkedPRState(links: PRLink[]) {
  const results = useQueries({ queries: links.map(link => ({ queryKey: key(link), queryFn: skipToken })) });
  const statuses = useQueries({
    queries: links.map(link => ({
      queryKey: forgeStatusKey('pr', link.remoteId, { ...link.remote, number: link.number }),
      queryFn: skipToken,
    })),
  });
  const confirmedMerges = useConfirmedPRMerges(links);
  return links.map((link, index) => {
    const cached = (results[index].data as Snapshot | undefined)?.pr;
    const base = cached && link.pr.status === 'merged' && cached.status !== 'merged' ? link.pr : cached;
    const status = statuses[index].data as ForgeStatus | undefined;
    const current = base ?? link.pr;
    const pr = applyForgePRStatus(current, status);
    if (confirmedMerges[index]) {
      return { ...link, pr: { ...pr, status: 'merged' as const, mergeable: undefined } };
    }
    if (!base) return undefined;
    return { ...link, pr };
  });
}
