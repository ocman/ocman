import { useContext } from 'react';
import type { FC, ReactNode } from 'react';
import { PreviewOwnerContext, PreviewSessionContext } from '../lib/previews';
import { previewStatusIsStale, useSharedPreview } from '../lib/sharedPreviews';
import { usePreviewCI } from '../lib/usePreviewCI';
import { usePreviewPRStatus } from '../lib/usePreviewPRStatus';
import { hasRichPreview } from '../lib/useProviderPreviews';
import type { PreviewProvider, PreviewResult } from '../lib/previews';
import { RelativeTime } from './RelativeTime';
import { PreviewRefreshButton } from './PreviewRefreshButton';
import { PRStatusBadge } from './PRStatusBadge';

// A page ID is opaque; its title alone labels it.
const label = (p: PreviewResult) => !p.title ? p.id : p.kind === 'page' ? p.title : `${p.id} ${p.title}`;

const FallbackLink: FC<{ preview: PreviewResult }> = ({ preview }) => preview.url
  ? <a className="gh-preview__title" href={preview.url} target="_blank" rel="noopener noreferrer">{preview.id}</a>
  : <span className="gh-preview__title">{preview.id}</span>;

// Forge statuses keep their old card colours.
const STATUS_CLASS: Record<string, string> = { Open: 'open', Draft: 'open', Merged: 'merged', Closed: 'closed' };

const RichCard: FC<{ preview: PreviewResult; badge?: ReactNode; details?: ReactNode }> = ({ preview, badge, details }) => {
  const owner = useContext(PreviewOwnerContext);
  const statusClass = STATUS_CLASS[preview.status ?? ''];
  const cls = `gh-preview gh-preview--${statusClass ?? 'commit'}${preview.kind === 'pr' ? ' gh-preview--pr' : ''}`;
  const body = <>
    <span className="gh-preview__icon">{badge ?? <i className={`bi ${preview.icon || 'bi-link-45deg'}`} aria-hidden="true" />}</span>
    <span className="gh-preview__body">
      <span className="gh-preview__title">{label(preview)}</span>
      {preview.image && <img className="gh-preview__image" src={`/api/previews/image?url=${encodeURIComponent(preview.image)}`} alt={preview.imageAlt ?? ''} onError={(event) => { event.currentTarget.hidden = true; }} />}
      {preview.description && <span className="gh-preview__description">{preview.description}</span>}
      <span className="gh-preview__meta">
        {statusClass ? <span className={`gh-preview__state gh-preview__state--${statusClass}`}>{preview.status}</span> : preview.status}
        {preview.status && preview.meta?.some(Boolean) && ' · '}
        {preview.meta?.filter(Boolean).join(' · ')}
        {preview.updatedAt && <> · <RelativeTime iso={preview.updatedAt} /></>}
        {preview.stale && ' · cached'}
      </span>
      {details}
    </span>
  </>;
  return preview.url ? <div className="gh-preview-frame">
    <a className={`${cls} gh-preview--refreshable`} href={preview.url} target="_blank" rel="noopener noreferrer" data-testid="provider-preview-card">{body}</a>
    <PreviewRefreshButton key={JSON.stringify([owner, preview.url])} preview={preview} owner={owner} />
  </div> : <div className={cls} data-testid="provider-preview-card">{body}</div>;
};

function RichPRCard({ preview, onReappear }: { preview: PreviewResult; onReappear?: () => void }) {
  const owner = useContext(PreviewOwnerContext);
  const { ref, visible, unresolved, state, label, icon, checks } = usePreviewCI(preview, owner, true, onReappear);
  const { status, mergeable, approved } = usePreviewPRStatus(preview, owner, visible);
  const mergeLabel = status === 'open' || status === 'draft' ? status === 'draft' || mergeable === false ? 'Not mergeable' : mergeable === true ? 'Mergeable' : undefined : undefined;
  const badge = STATUS_CLASS[preview.status ?? ''] && <PRStatusBadge status={status} verification={previewStatusIsStale(preview) ? 'status-unverified' : undefined} ci={state} checks={checks} checksPending={unresolved} mergeable={mergeable} approved={approved} />;
  const details = <span className="gh-preview__meta"><span ref={ref} className="gh-preview__meta" aria-label={label} data-ci-state={unresolved || previewStatusIsStale(preview) ? 'unverified' : state}>
    <i className={`bi ${icon}`} aria-hidden="true" /> {label}
  </span><span className="gh-preview__meta">
    {(mergeLabel || approved === true) && <span aria-hidden="true">·</span>}
    {mergeLabel && <span>{mergeLabel}</span>}
    {mergeLabel && approved === true && ' · '}
    {approved === true && <span>Approved</span>}
  </span></span>;
  return <RichCard preview={preview} badge={badge || undefined} details={details} />;
}

const NOTICE: Partial<Record<PreviewResult['state'], string>> = {
  connect: 'Private. Add a token under Settings → Link previews to preview it.',
  expired: 'The saved token expired. Replace it under Settings → Link previews.',
  denied: 'The saved token cannot view this.',
};

/** One provider preview: a rich card, or a plain link saying why there is none. */
export const ProviderPreview: FC<{ preview: PreviewResult; providers: PreviewProvider[]; refreshChecks?: boolean; onReappear?: () => void }> = ({ preview: initial, providers, onReappear }) => {
  const owner = useContext(PreviewOwnerContext);
  const session = useContext(PreviewSessionContext);
  const preview = useSharedPreview(owner, initial);
  if (hasRichPreview(preview)) return preview.kind === 'pr' && preview.url
    ? <RichPRCard key={session} preview={preview} onReappear={onReappear} /> : <RichCard preview={preview} />;
  if (preview.choices?.length) return (
    <div className="gh-preview" data-testid="provider-preview-choices">
      <span className="gh-preview__icon"><i className="bi bi-files" aria-hidden="true" /></span>
      <span className="gh-preview__body">
        <span className="gh-preview__title">{preview.id}</span>
        <span className="gh-preview__meta">Several pages match:</span>
        {preview.choices.map((c) => <a key={c.url} className="gh-preview__meta" href={c.url} target="_blank" rel="noopener noreferrer">{c.title}</a>)}
      </span>
    </div>
  );
  const notice = NOTICE[preview.state];
  // not_found / error / rate limited: the plain link is the safe fallback.
  if (!notice) return preview.url ? <div className="gh-preview"><span className="gh-preview__body"><FallbackLink preview={preview} /></span></div> : null;
  const name = providers.find((p) => p.id === preview.provider)?.name ?? preview.provider;
  return (
    <div className="gh-preview" data-testid="provider-preview-notice">
      <span className="gh-preview__icon"><i className="bi bi-lock" aria-hidden="true" /></span>
      <span className="gh-preview__body">
        <FallbackLink preview={preview} />
        <span className="gh-preview__meta">{name}: {notice}</span>
      </span>
    </div>
  );
};
