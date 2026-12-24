import { createContext } from 'react';
import type { PreviewResult } from './previews';

export const ConversationPreviewContext = createContext<{
  previews: ReadonlyMap<string, PreviewResult>;
  forgeHosts: ReadonlySet<string>;
} | null>(null);
export const ConversationAnchorContext = createContext<((href: string) => () => void) | null>(null);

export function previewLinkKey(href: string, forgeHosts: ReadonlySet<string>) {
  const url = new URL(href);
  let path = url.pathname.replace(/\/$/, '');
  // Match the resolver's resource paths, but leave the anchor's href alone.
  if (forgeHosts.has(url.host)) path = path.replace(/^(\/[^/]+\/[^/]+\/(?:pulls?|issues|commit)\/[^/]+)\/.*$/, '$1');
  if (url.hostname === 'linear.app') path = path.replace(/^(\/[^/]+\/issue\/[^/]+)\/.*$/, '$1');
  return `${url.origin}${path}`;
}
