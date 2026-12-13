import { skipToken, useQueries, type QueryClient } from '@tanstack/react-query';
import type { PRLink } from './prWorkflowApi';

const key = (link: PRLink) => ['linked-pr', link.remoteId, link.remote.host, link.remote.repo, link.number];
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

// Only forge data is shared. Watch settings and errors belong to the session.
export function beginLinkedPRRead(client: QueryClient) {
  const read = ++order;
  return (links: PRLink[]) => {
    for (const link of links) {
      if (link.metadataUnavailable) continue;
      const next = { order: read, pr: link.pr };
      client.setQueryData<Snapshot>(key(link), old => !old || isNewer(next, old) ? next : undefined);
    }
  };
}

export function useLinkedPRState(links: PRLink[]) {
  const results = useQueries({ queries: links.map(link => ({ queryKey: key(link), queryFn: skipToken })) });
  return links.map((link, index) => {
    const pr = (results[index].data as Snapshot | undefined)?.pr;
    if (!pr) return undefined;
    if (link.pr.status === 'merged' && pr.status !== 'merged') return link;
    return { ...link, pr };
  });
}
