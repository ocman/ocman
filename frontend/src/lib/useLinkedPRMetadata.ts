import { useQuery, useQueryClient } from '@tanstack/react-query';
import { beginLinkedPRRead } from './linkedPRState';
import { PR_METADATA_KEY } from './prMetadataKey';
import { prWorkflowApi, type PRLink, type PRSidebarResponse } from './prWorkflowApi';

export const linkedPRKey = ({ remote, number }: PRLink) => `${remote.host}/${remote.repo}#${number}`;

/**
 * Confirms a session's saved PR links with the forge and shares what it finds.
 * A saved link can name a replaced head, whose checks say nothing about the PR.
 */
export function useLinkedPRMetadata(id: string, platform: string, links: PRLink[], { enabled, onSnapshotStatus }: {
  enabled: boolean;
  /** The owner has no usable snapshot of the links yet. */
  onSnapshotStatus?: () => void;
}) {
  const client = useQueryClient();
  return useQuery({
    queryKey: [PR_METADATA_KEY, platform, id, links.map(linkedPRKey)],
    queryFn: async ({ signal }) => {
      const publish = beginLinkedPRRead(client);
      const result = await prWorkflowApi.metadata(id, platform, signal);
      if (!signal.aborted) {
        if (result.snapshotStatus) onSnapshotStatus?.();
        else publish(result.pullRequests);
      }
      return result;
    },
    enabled: enabled && links.length > 0,
    staleTime: 0,
    refetchOnMount: 'always',
    retry: false,
  });
}

/** Keys of the links whose current state the forge confirmed. */
export function confirmedPRKeys(result?: PRSidebarResponse): ReadonlySet<string> {
  if (!result || result.snapshotStatus) return new Set();
  return new Set(result.pullRequests.filter(link => !link.metadataUnavailable && !link.stale).map(linkedPRKey));
}
