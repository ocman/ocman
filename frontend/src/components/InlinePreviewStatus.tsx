import { useContext } from 'react';
import { PreviewOwnerContext, PreviewSessionContext, type PreviewResult } from '../lib/previews';
import { useSharedPreview } from '../lib/sharedPreviews';
import { hasRichPreview } from '../lib/useProviderPreviews';
import { usePreviewCI } from '../lib/usePreviewCI';
import styles from './InlinePreviewStatus.module.css';

export function InlinePreviewStatus({ preview: initial }: { preview: PreviewResult }) {
  const owner = useContext(PreviewOwnerContext);
  const session = useContext(PreviewSessionContext);
  const preview = useSharedPreview(owner, initial);
  if (!hasRichPreview(preview)) return null;
  if (preview.kind === 'pr' && preview.url && (preview.provider === 'github' || preview.provider.startsWith('forgejo:'))) {
    return <InlineCI key={JSON.stringify([owner, session, preview.url, preview.headSha])} preview={preview} owner={owner} />;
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

function InlineCI({ preview, owner }: { preview: PreviewResult; owner: string }) {
  const { ref, state, label, icon } = usePreviewCI(preview, owner, true);
  return <span ref={ref}>{state !== 'unknown' && <StatusIcon label={label} icon={icon} state={state} />}</span>;
}

function StatusIcon({ label, icon, state }: { label: string; icon: string; state?: string }) {
  return <span className={styles.badge} role="img" aria-label={label} title={label} data-ci-state={state}>
    <i className={`bi ${icon}`} aria-hidden="true" />
  </span>;
}
