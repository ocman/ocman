import { skipToken, useQueries, type QueryClient } from '@tanstack/react-query';
import type { PRLink } from './prWorkflowApi';

const key = (link: PRLink) => ['linked-pr', link.remoteId, link.remote.host, link.remote.repo, link.number];
interface Snapshot { order: number; pr: PRLink['pr'] }
let order = 0;

// Only forge data is shared. Watch settings and errors belong to the session.
export function beginLinkedPRRead(client: QueryClient) {
  const read = ++order;
  return (links: PRLink[]) => {
    for (const link of links) {
      if (link.metadataUnavailable) continue;
      client.setQueryData<Snapshot>(key(link), old => {
        if (old && (old.order > read || old.pr.status === 'merged' && link.pr.status !== 'merged' ||
          Date.parse(old.pr.updatedAt) > Date.parse(link.pr.updatedAt))) return undefined;
        return { order: read, pr: link.pr };
      });
    }
  };
}

export function useLinkedPRState(links: PRLink[]) {
  const results = useQueries({ queries: links.map(link => ({ queryKey: key(link), queryFn: skipToken })) });
  return links.map((link, index) => {
    const pr = (results[index].data as Snapshot | undefined)?.pr;
    return pr ? { ...link, pr } : undefined;
  });
}
