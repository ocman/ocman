import { createContext } from 'react';
import type { PreviewResult } from './previews';

export const ConversationPreviewContext = createContext<ReadonlyMap<string, PreviewResult> | null>(null);

export function previewLinkKey(href: string) {
  const url = new URL(href);
  // Linear's resource identity ends at its issue key, not the optional slug.
  const path = url.hostname === 'linear.app'
    ? url.pathname.replace(/^(\/[^/]+\/issue\/[^/]+)\/.*$/, '$1')
    : url.pathname.replace(/\/$/, '');
  return `${url.origin}${path}`;
}

// User messages are plain text. Keep delimiters outside the clickable URL.
export function* conversationURLs(text: string) {
  for (const match of text.matchAll(/https?:\/\/[^\s<>()"'`]+/g)) {
    const raw = match[0].replace(/[.,;:!?\]}]+$/, '');
    if (URL.canParse(raw)) yield { href: raw, index: match.index };
  }
}
