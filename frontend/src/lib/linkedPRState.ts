import { skipToken, useQueries, useQuery, type QueryClient } from '@tanstack/react-query';
import type { PRLink } from './prWorkflowApi';

const key = (link: PRLink) => ['linked-pr', link.remoteId, link.remote.host, link.remote.repo, link.number];
const mergeIdentity = ({ remote: { host, repo }, number }: PRLink) =>
  JSON.stringify([host, host === 'github.com' ? repo.toLowerCase() : repo, number]);
const mergedKey = ['linked-pr-merged'];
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
      if (link.metadataUnavailable || link.stale) continue;
      const next = { order: read, pr: link.pr };
      client.setQueryData<Snapshot>(key(link), old => !old || isNewer(next, old) ? next : undefined);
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

export function useLinkedPRState(links: PRLink[]) {
  const results = useQueries({ queries: links.map(link => ({ queryKey: key(link), queryFn: skipToken })) });
  const { data: merged } = useQuery<ReadonlySet<string>>({ queryKey: mergedKey, queryFn: skipToken, gcTime: Infinity });
  return links.map((link, index) => {
    const cached = (results[index].data as Snapshot | undefined)?.pr;
    const pr = cached && link.pr.status === 'merged' && cached.status !== 'merged' ? link.pr : cached;
    if (merged?.has(mergeIdentity(link))) {
      const current = pr ?? link.pr;
      return { ...link, pr: { ...current, status: 'merged' as const, mergeable: undefined } };
    }
    if (!pr) return undefined;
    return { ...link, pr };
  });
}
