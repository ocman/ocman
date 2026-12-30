import { skipToken, useQuery } from '@tanstack/react-query';
import { PREVIEW_AUTH_EVENT } from './previews';
import type { PreviewResult } from './previews';
import { queryClient } from './queryClient';
import { prChecksCacheKey } from './prChecksCache';
import { applyForgePRStatus, beginForgeStatusRead, useConfirmedMerges, useForgeStatus } from './forgeItemStatus';

export function previewPRContext(preview: PreviewResult, url: string) {
  const [repo, number] = preview.id.split('#');
  const status = preview.status === 'Merged' ? 'merged' : preview.status === 'Closed' ? 'closed' : preview.status === 'Draft' ? 'draft' : 'open';
  return { host: new URL(url).host, repo, number: Number(number), headSha: preview.headSha, updatedAt: preview.updatedAt ?? '', status } as const;
}

/** A merge is terminal, so it stays current even on a cached preview. */
export const previewStatusIsStale = (preview: PreviewResult) => !!preview.stale && preview.status !== 'Merged';

export function previewChecksKeys(preview: PreviewResult, url: string, owner: string) {
  const { host, repo, headSha = '' } = previewPRContext(preview, url);
  return [prChecksCacheKey(host, repo, headSha), `${owner}\0${url}\0${headSha}`] as const;
}

const prefix = ['link-preview'] as const;
queryClient.setQueryDefaults(prefix, { gcTime: 60_000 });

interface Snapshot {
  order: number;
  /** Latest read that failed to revalidate this preview. */
  failedRead: number;
  preview: PreviewResult;
}

let authChange = 0;

if (typeof window !== 'undefined') {
  window.addEventListener(PREVIEW_AUTH_EVENT, () => {
    authChange = beginForgeStatusRead();
    queryClient.removeQueries({ queryKey: prefix });
  });
}

export const beginPreviewRead = beginForgeStatusRead;
export const previewReadIsCurrent = (read: number) => read > authChange;

function previewKey(owner: string, preview: PreviewResult) {
  return [...prefix, owner, preview.provider, preview.workspace, preview.kind, preview.id, preview.url] as const;
}

export function publishPreview(owner: string, preview: PreviewResult, read: number) {
  if (!preview.url || !previewReadIsCurrent(read)) return;
  queryClient.setQueryData<Snapshot>(previewKey(owner, preview), (previous) => {
    const unavailable = preview.state === 'error' || preview.state === 'rate_limited';
    const failedRead = Math.max(previous?.failedRead ?? 0, unavailable || preview.stale ? read : 0);
    const kept = previous && { ...previous, failedRead };
    if (previous && (previous.order > read || unavailable)) return kept;
    // Keep explicitly refreshed checks and approval on identical metadata reads.
    const old = previous?.preview;
    if (old?.state === 'ok' && preview.state === 'ok' && preview.kind === 'pr' &&
      ((old.status === 'Merged' && preview.status !== 'Merged') || Date.parse(old.updatedAt ?? '') > Date.parse(preview.updatedAt ?? ''))) return kept;
    if (old && preview.state === 'ok' && old.state === 'ok' && old.headSha === preview.headSha && old.updatedAt === preview.updatedAt && old.status === preview.status) {
      preview = { ...preview, checks: preview.checks ?? old.checks, prStatus: preview.prStatus ?? old.prStatus };
    }
    // A read that began before the last failure cannot clear the stale state.
    if (old?.stale && preview.state === 'ok' && read < failedRead) preview = { ...preview, stale: true };
    return { order: read, failedRead, preview };
  });
}

/** Record a failed refresh: only reads that begin after it can verify the cached preview. */
export function publishFailedPreviewRead(owner: string, preview: PreviewResult, read: number) {
  if (!preview.url || !previewReadIsCurrent(read)) return;
  queryClient.setQueryData<Snapshot>(previewKey(owner, preview), previous =>
    previous && { ...previous, failedRead: Math.max(previous.failedRead, read) });
}

/** The identity a linked PR has for the same pull request. */
function linkedPRIdentity(preview: PreviewResult) {
  const { kind, provider, url, status } = preview;
  const forgejo = provider.startsWith('forgejo:');
  if (kind !== 'pr' || !url || !status || (provider !== 'github' && !forgejo)) return undefined;
  if (status !== 'Open' && status !== 'Draft' && status !== 'Closed' && status !== 'Merged') return undefined;
  const pr = previewPRContext(preview, url);
  // URL parsing drops an explicit default port, which linked PRs keep.
  return { ...pr, host: forgejo ? provider.slice('forgejo:'.length) : pr.host };
}

const previewStatuses = { open: 'Open', draft: 'Draft', closed: 'Closed', merged: 'Merged' };

export function useSharedPreview(owner: string, preview: PreviewResult) {
  const { data } = useQuery<Snapshot>({ queryKey: previewKey(owner, preview), queryFn: skipToken, subscribed: !!preview.url }, queryClient);
  const current = data?.preview ?? preview;
  const pr = linkedPRIdentity(current);
  const shared = useForgeStatus('pr', owner, pr);
  const [merged] = useConfirmedMerges(queryClient, [pr]);
  if (!pr) return current;
  const latest = applyForgePRStatus(pr, shared);
  const status = merged ? 'Merged' : previewStatuses[latest.status];
  if (latest === pr && status === current.status) return current;
  const sameRevision = latest.headSha === pr.headSha && latest.updatedAt === pr.updatedAt && status === current.status;
  const verified = latest !== pr && shared && data && shared.read > Math.max(data.order, data.failedRead);
  return {
    ...current,
    status,
    updatedAt: latest.updatedAt || current.updatedAt,
    headSha: latest.headSha,
    stale: verified ? false : current.stale,
    checks: latest.headSha === pr.headSha ? current.checks : undefined,
    prStatus: sameRevision ? current.prStatus : undefined,
  };
}
