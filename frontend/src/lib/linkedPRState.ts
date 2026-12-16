import { skipToken, useQueries, type QueryClient } from '@tanstack/react-query';
import type { PRLink } from './prWorkflowApi';

const key = (link: PRLink) => ['linked-pr', link.remoteId, link.remote.host, link.remote.repo, link.number];
const mergeIdentity = (link: PRLink) => JSON.stringify([link.remote.host, link.remote.repo, link.number]);
const mergeKey = (identity: string) => ['linked-pr-merged', identity];
interface Snapshot { order: number; pr: PRLink['pr'] }
let order = 0;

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
  const read = ++order;
  return (links: PRLink[]) => {
    for (const link of links) {
      if (link.metadataUnavailable) continue;
      const next = { order: read, pr: link.pr };
      client.setQueryData<Snapshot>(key(link), old => !old || isNewer(next, old) ? next : undefined);
      if (link.pr.status === 'merged') client.setQueryData(mergeKey(mergeIdentity(link)), true);
    }
  };
}

export function useLinkedPRState(links: PRLink[]) {
  const results = useQueries({ queries: links.map(link => ({ queryKey: key(link), queryFn: skipToken })) });
  const identities = [...new Set(links.map(mergeIdentity))];
  const merges = useQueries({ queries: identities.map(identity => ({ queryKey: mergeKey(identity), queryFn: skipToken })) });
  const merged = new Set(identities.filter((_, index) => merges[index].data === true));
  return links.map((link, index) => {
    const cached = (results[index].data as Snapshot | undefined)?.pr;
    const pr = cached && link.pr.status === 'merged' && cached.status !== 'merged' ? link.pr : cached;
    if (merged.has(mergeIdentity(link))) {
      const current = pr ?? link.pr;
      return { ...link, pr: { ...current, status: 'merged' as const, mergeable: undefined } };
    }
    if (!pr) return undefined;
    return { ...link, pr };
  });
}
