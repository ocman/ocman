import { fetchPreviewPRStatus, type PreviewResult } from './previews';
import { previewPRContext } from './sharedPreviews';
import { usePRMergeability } from './usePRMergeability';

export function usePreviewPRStatus(preview: PreviewResult, owner: string, visible: boolean) {
  const url = preview.url!;
  const pr = previewPRContext(preview, url);
  const supported = preview.provider === 'github' || preview.provider.startsWith('forgejo:');
  const loaded = usePRMergeability(pr, '', owner, '', visible && supported && pr.status !== 'merged',
    (signal, refresh) => fetchPreviewPRStatus(url, owner, signal, refresh), true);
  return { status: pr.status, ...(pr.status === 'merged' ? preview.prStatus ?? loaded : loaded) };
}
