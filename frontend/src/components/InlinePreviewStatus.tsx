import { useContext } from 'react';
import { PreviewOwnerContext, PreviewSessionContext, type PreviewResult } from '../lib/previews';
import { previewPRContext, previewStatusIsStale, useSharedPreview } from '../lib/sharedPreviews';
import { hasRichPreview } from '../lib/useProviderPreviews';
import { usePreviewCI } from '../lib/usePreviewCI';
import { usePreviewPRStatus } from '../lib/usePreviewPRStatus';
import { PRStatusBadge } from './PRStatusBadge';
import styles from './InlinePreviewStatus.module.css';

export function InlinePreviewStatus({ preview: initial }: { preview: PreviewResult }) {
  const owner = useContext(PreviewOwnerContext);
  const session = useContext(PreviewSessionContext);
  const preview = useSharedPreview(owner, initial);
  if (!hasRichPreview(preview)) return null;
  if (preview.kind === 'pr' && preview.url && ['Open', 'Draft', 'Merged', 'Closed'].includes(preview.status ?? '')) {
    const { status } = previewPRContext(preview, preview.url);
    const liveChecks = preview.provider === 'github' || preview.provider.startsWith('forgejo:');
    if (liveChecks && (status === 'open' || status === 'draft')) {
      return <ActivePRStatus key={JSON.stringify([owner, session, preview.url, preview.headSha])} preview={preview} owner={owner} />;
    }
    return <PRStatusBadge inline status={status} verification={previewStatusIsStale(preview) ? 'status-unverified' : undefined} approved={preview.prStatus?.approved} />;
  }
  if ((preview.kind === 'issue' || preview.kind === 'ticket') && preview.status) {
    const status = preview.status.toLowerCase();
    const icon = /^(done|closed|resolved|completed)$/.test(status) ? 'bi-check-circle'
      : /^(in progress|in review)$/.test(status) ? 'bi-circle-half'
      : /^(open|to do|todo|backlog)$/.test(status) ? 'bi-circle' : 'bi-record-circle';
    return <StatusIcon label={`Ticket status: ${preview.status}`} icon={icon} />;
  }
  return null;
}

function ActivePRStatus({ preview, owner }: { preview: PreviewResult; owner: string }) {
  const { ref, visible, unresolved, state, checks } = usePreviewCI(preview, owner, true);
  const { status, mergeable, approved } = usePreviewPRStatus(preview, owner, visible);
  return <span ref={ref}><PRStatusBadge inline status={status} verification={previewStatusIsStale(preview) ? 'status-unverified' : undefined} ci={state} checks={checks} checksPending={unresolved} mergeable={mergeable} approved={approved} /></span>;
}

function StatusIcon({ label, icon }: { label: string; icon: string }) {
  return <span className={styles.badge} role="img" aria-label={label} title={label}>
    <i className={`bi ${icon}`} aria-hidden="true" />
  </span>;
}
