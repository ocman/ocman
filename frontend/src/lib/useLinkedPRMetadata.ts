import { useQuery, useQueryClient } from '@tanstack/react-query';
import { beginLinkedPRRead } from './linkedPRState';
import { PR_METADATA_KEY } from './prMetadataKey';
import { prWorkflowApi, type PRLink } from './prWorkflowApi';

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
      const result = await prWorkflowApi.metadata(id, platform, signal).catch((error: unknown) => {
        if (!signal.aborted) publish(links, true);
        throw error;
      });
      if (signal.aborted) return result;
      if (result.snapshotStatus) {
        publish(links, true);
        onSnapshotStatus?.();
      } else publish(result.pullRequests);
      return result;
    },
    enabled: enabled && links.length > 0,
    staleTime: 0,
    refetchOnMount: 'always',
    retry: false,
  });
}
