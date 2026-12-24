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

// User messages are plain text. Keep delimiters outside the clickable URL, and
// end one that labels a Markdown link before the link's target.
export function* conversationURLs(text: string) {
  for (const match of text.matchAll(/https?:\/\/(?:(?!\]\()[^\s<>"'`])+/g)) {
    const opens: number[] = [];
    let end = match[0].length;
    for (let i = 0; i < end; i++) {
      if (match[0][i] === '(') opens.push(i);
      if (match[0][i] === ')' && opens.pop() === undefined) {
        end = i;
        break;
      }
    }
    const raw = match[0].slice(0, opens[0] ?? end).replace(/[.,;:!?\]}]+$/, '');
    if (URL.canParse(raw)) yield { href: raw, index: match.index };
  }
}
