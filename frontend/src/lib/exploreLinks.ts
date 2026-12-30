import { createContext } from 'react';

export const ExploreLinksContext = createContext('');
export const EXPLORE_FILE_PARAM = 'exploreFile';
const EXPLORE_FILE_PREFIX = 'ocman://explore/file/';

export function isExploreFilePath(path: string): boolean {
  return !/[\\\p{Cc}]/u.test(path) && !/^[a-z]:/i.test(path) &&
    path.split('/').every(part => part && part !== '.' && part !== '..');
}

export function relativeExploreFile(path: string, directory: string): string | undefined {
  const root = directory.replace(/\/+$/, '');
  if (!root.startsWith('/') || !path.startsWith(root + '/')) return;
  const relative = path.slice(root.length + 1);
  if (isExploreFilePath(relative)) return relative;
}

export function fileLinkPath(href: string, directory: string): string | undefined {
  const localFile = /^file:\/\/(?=\/(?!\/))/i.test(href);
  if (localFile) href = href.slice('file://'.length);
  let raw: string;
  const absolute = href.startsWith('/');
  if (href.startsWith(EXPLORE_FILE_PREFIX)) {
    raw = href.slice(EXPLORE_FILE_PREFIX.length);
  } else if (absolute) {
    if (!directory || href.startsWith('//')) return;
    raw = href;
  } else {
    if (!directory || /^[^/]*:/.test(href)) return;
    raw = href.replace(/^\.\//, '');
  }
  // Decode each segment without allowing escaped separators or normalizing dot segments.
  if (/[?#]|%2f/i.test(raw)) return;
  try {
    const decoded = decodeURIComponent(raw);
    if (absolute) {
      // "./" marks a path relative to the session directory. Explorer will
      // resolve it against the Git root, which may be an ancestor.
      const relative = relativeExploreFile(decoded, directory);
      if (relative) return './' + relative;
      // Explorer checks paths outside the working subdirectory against the
      // owner-reported checkout root and file list before reading them.
      const tempRoot = decoded.match(/^\/(?:private\/|var\/)?tmp\//)?.[0];
      if (localFile && isExploreFilePath(decoded.slice(1)) && (!tempRoot || directory.startsWith(tempRoot))) return decoded;
    } else if (isExploreFilePath(decoded)) return decoded;
  } catch {
    // Malformed percent escapes are not file links.
  }
}
