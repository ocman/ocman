import { useState, useMemo, useCallback, useSyncExternalStore } from 'react';
import type { FC, ReactNode } from 'react';
import { extractCustomLinks, loadLinkPreviewRules } from '../lib/linkPreviewRules';
import type { LinkPreviewRule } from '../lib/linkPreviewRules';
import { ConversationAnchorContext, ConversationPreviewContext, previewLinkKey } from '../lib/conversationPreviewLinks';
import { useUiStore } from '../lib/uiStore';
import { MarkdownPreviewLink } from './MarkdownPreviewLink';
import { ProviderPreview } from './ProviderLinkPreview';
import { Skeleton } from './Skeleton';
import { hasRichPreview, needsCard, useProviderPreviews } from '../lib/useProviderPreviews';
import './GitHubLinkPreview.css';

// Share custom link-preview rules across every LinkPreviewStrip instance so
// mounting 100 messages registers one window listener instead of 100.
// Reload whenever the first subscriber mounts so edits saved in Settings
// while no strips were mounted are picked up immediately on return.
let cachedCustomRules: LinkPreviewRule[] = [];
const customRuleListeners = new Set<() => void>();
let customRulesBound = false;

function reloadSharedCustomRules() {
  loadLinkPreviewRules()
    .then((rules) => {
      cachedCustomRules = rules;
      for (const listener of customRuleListeners) listener();
    })
    .catch(() => {});
}

function subscribeCustomRules(listener: () => void) {
  const wasEmpty = customRuleListeners.size === 0;
  customRuleListeners.add(listener);
  if (!customRulesBound) {
    customRulesBound = true;
    window.addEventListener('ocman:link-preview-rules-changed', reloadSharedCustomRules);
  }
  if (wasEmpty) {
    reloadSharedCustomRules();
  }
  return () => {
    customRuleListeners.delete(listener);
    if (customRuleListeners.size === 0 && customRulesBound) {
      customRulesBound = false;
      window.removeEventListener('ocman:link-preview-rules-changed', reloadSharedCustomRules);
    }
  };
}

function getSharedCustomRules() {
  return cachedCustomRules;
}

/**
 * Shares resolved provider status with links in the message. Shows full
 * cards when enabled, or compact links for references without an anchor.
 */
export const LinkPreviewStrip: FC<{ text: string; children?: ReactNode }> = ({ text, children }) => {
  const showCards = useUiStore((s) => s.showLinkPreviewCards);
  const customRules = useSyncExternalStore(subscribeCustomRules, getSharedCustomRules, getSharedCustomRules);
  const [anchors, setAnchors] = useState<ReadonlyMap<string, number>>(() => new Map());
  const registerAnchor = useCallback((href: string) => {
    const change = (delta: number) => setAnchors((current) => {
      const count = (current.get(href) ?? 0) + delta;
      const next = new Map(current);
      if (count > 0) next.set(href, count);
      else next.delete(href);
      return next;
    });
    change(1);
    return () => change(-1);
  }, []);

  const provider = useProviderPreviews(text);
  // A resolved provider card replaces its custom rule's plain fallback card.
  const richIds = new Set(provider.previews.filter(hasRichPreview).map((p) => p.id));
  const allCustom = extractCustomLinks(text, customRules);
  const customLinks = allCustom.filter(({ label }) => !richIds.has(label));
  // A plain provider fallback is redundant where a custom rule card exists.
  const customLabels = new Set(allCustom.map(({ label }) => label));
  const providerPreviews = provider.previews.filter((p) => needsCard(p) || !customLabels.has(p.id));

  const inline = useMemo(() => {
    const valid = provider.previews.filter((p) => p.url && URL.canParse(p.url));
    const forgeHosts = new Set(valid.flatMap((p) => p.provider === 'github' || p.provider.startsWith('forgejo:')
      ? [new URL(p.url!).host] : []));
    return { forgeHosts, previews: new Map(valid.map((p) => [previewLinkKey(p.url!, forgeHosts), p])) };
  }, [provider.previews]);
  if (!showCards) {
    const destinations = new Set(Array.from(anchors.keys(), (href) => new URL(href).href));
    const inlineLinks = new Set(Array.from(anchors.keys(), (href) => previewLinkKey(href, inline.forgeHosts)));
    // Bare ticket IDs and rule matches have no anchor in the source text.
    // Keep them available as compact links, including distinct ambiguous matches.
    const references = new Map<string, string>();
    for (const { url, label } of customLinks) {
      if (!destinations.has(url)) references.set(url, label);
    }
    for (const p of providerPreviews) {
      if (p.url && URL.canParse(p.url) && !inlineLinks.has(previewLinkKey(p.url, inline.forgeHosts))) references.set(p.url, p.id);
      for (const { url, title } of p.choices ?? []) references.set(url, title);
    }
    return <ConversationPreviewContext.Provider value={inline}>
      <ConversationAnchorContext.Provider value={registerAnchor}>{children}</ConversationAnchorContext.Provider>
      {references.size > 0 && <div className="oc-link-preview-references">
        {[...references].map(([href, label]) =>
          <MarkdownPreviewLink key={href} href={href} target="_blank" rel="noopener noreferrer">{label}</MarkdownPreviewLink>)}
      </div>}
    </ConversationPreviewContext.Provider>;
  }

  // A custom fallback already takes up its card's space while the provider loads.
  const fallbackKeys = new Set(customLinks.flatMap(({ label, url }) => [label, url.split('#')[0]]));
  const skeletons = provider.pendingCandidates.filter((key) => !fallbackKeys.has(key));
  return (
    <ConversationPreviewContext.Provider value={inline}>
    <ConversationAnchorContext.Provider value={null}>{children}</ConversationAnchorContext.Provider>
    {(customLinks.length > 0 || providerPreviews.length > 0 || skeletons.length > 0) &&
    <div className="gh-preview-strip" data-testid="gh-preview-strip" aria-busy={provider.pendingCandidates.length > 0 || undefined}>
      {providerPreviews.map((p) => (
        <ProviderPreview key={[p.provider, p.workspace, p.kind, p.id].join('\u0000')} preview={p} providers={provider.providers} refreshChecks={provider.refreshChecks} onReappear={provider.refresh} />
      ))}
      {skeletons.map((key) => (
        <div key={key} className="gh-preview gh-preview--skeleton" data-testid="link-preview-skeleton" aria-hidden="true">
          <Skeleton className="gh-preview__skeleton-icon" />
          <span className="gh-preview__body">
            <span className="gh-preview__skeleton-row"><Skeleton className="oc-skeleton-line" style={{ width: '55%' }} /></span>
            <span className="gh-preview__skeleton-row gh-preview__meta"><Skeleton className="oc-skeleton-line" style={{ width: '30%' }} /></span>
          </span>
        </div>
      ))}
      {customLinks.map(({ url, label }) => (
        <a className="gh-preview gh-preview--commit" key={url} href={url} target="_blank" rel="noopener noreferrer">
          <span className="gh-preview__icon"><i className="bi bi-link-45deg" aria-hidden="true" /></span>
          <span className="gh-preview__body">
            <span className="gh-preview__title">{label}</span>
            <span className="gh-preview__meta">{new URL(url).hostname}</span>
          </span>
          <span className="gh-preview__external" aria-hidden="true"><i className="bi bi-arrow-up-right" /></span>
        </a>
      ))}
    </div>}
    </ConversationPreviewContext.Provider>
  );
};
