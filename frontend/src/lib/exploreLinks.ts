import { createContext } from 'react';

export const ExploreLinksContext = createContext(false);
export const EXPLORE_FILE_PARAM = 'exploreFile';
const EXPLORE_FILE_PREFIX = 'ocman://explore/file/';

export function isExploreFilePath(path: string): boolean {
  return !/[\\\p{Cc}]/u.test(path) && !/^[a-z]:/i.test(path) &&
    path.split('/').every(part => part && part !== '.' && part !== '..');
}

export function fileLinkPath(href: string, allowRelative: boolean): string | undefined {
  let raw: string;
  if (href.startsWith(EXPLORE_FILE_PREFIX)) {
    raw = href.slice(EXPLORE_FILE_PREFIX.length);
  } else {
    // Leave app routes, external URLs, and anchors to the normal link renderer.
    if (!allowRelative || href.startsWith('/') || /^[^/]*:/.test(href)) return;
    raw = href.replace(/^\.\//, '');
  }
  // Decode each segment without allowing escaped separators or normalizing dot segments.
  if (/[?#]|%2f/i.test(raw)) return;
  try {
    const path = decodeURIComponent(raw);
    if (isExploreFilePath(path)) return path;
  } catch {
    // Malformed percent escapes are not file links.
  }
}
