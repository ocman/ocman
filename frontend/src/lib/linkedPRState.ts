import { skipToken, useQueries, useQueryClient, type QueryClient } from '@tanstack/react-query';
import { applyForgePRStatus, beginForgeStatusRead, forgeStatusKey, publishConfirmedMerge, publishForgeStatus, useConfirmedMerges, type ForgeStatus } from './forgeItemStatus';
import type { PRLink } from './prWorkflowApi';

const key = (link: PRLink) => ['linked-pr', link.remoteId, link.remote.host, link.remote.repo, link.number];
const verificationKey = (link: PRLink) => ['linked-pr-verified', ...key(link).slice(1)];
interface Verification { order: number; verified: boolean }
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
  /** With `failed`, the read returned nothing and `links` are only the saved ones. */
  return (links: PRLink[], failed = false) => {
    for (const link of links) {
      const verified = !failed && !link.metadataUnavailable && !link.stale;
      client.setQueryData<Verification>(verificationKey(link), old => !old || read >= old.order ? { order: read, verified } : undefined);
      if (!verified) continue;
      const next = { order: read, pr: link.pr };
      client.setQueryData<Snapshot>(key(link), old => !old || isNewer(next, old) ? next : undefined);
      publishForgeStatus(client, 'pr', link.remoteId, { ...link.pr, ...link.remote, number: link.number }, read);
      if (link.pr.status === 'merged') publishConfirmedMerge(client, { ...link.remote, number: link.number });
    }
  };
}

/**
 * Whether the newest linked PR read by any view confirmed what each link shows,
 * or undefined before the first read. Its head must come from a forge read too:
 * a saved one may have been replaced.
 */
export function useLinkedPRVerification(links: PRLink[]): (boolean | undefined)[] {
  const results = useQueries({ queries: links.map(link => ({ queryKey: verificationKey(link), queryFn: skipToken })) });
  const statuses = useQueries({ queries: links.map(link => ({
    queryKey: forgeStatusKey('pr', link.remoteId, { ...link.remote, number: link.number }),
    queryFn: skipToken,
  })) });
  return links.map((link, index) => {
    const verification = results[index].data as Verification | undefined;
    const head = (statuses[index].data as ForgeStatus | undefined)?.headSha;
    return verification && verification.verified && head === link.pr.headSha;
  });
}

/** A confirmed merge is terminal across owners, without sharing their metadata. */
export function useConfirmedPRMerges(links: PRLink[]) {
  return useConfirmedMerges(useQueryClient(), links.map(link => ({ ...link.remote, number: link.number })));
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
