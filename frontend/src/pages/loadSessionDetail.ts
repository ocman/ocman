import { matchPath } from 'react-router-dom';

let pending: Promise<typeof import('./session-detail')> | undefined;

export function loadSessionDetail() {
  // Share the promise so the route waits for Vite's CSS preloads too.
  return pending ??= import('./session-detail').catch(error => {
    pending = undefined;
    throw error;
  });
}

/** Best effort: the route retries the load and reports errors when it opens. */
export function preloadSessionDetail() {
  loadSessionDetail().catch(() => {});
}

/** Load code only; AuthGate still owns all authenticated route work. */
export function warmDirectSessionRoute(pathname: string) {
  if (matchPath('/session/:id', pathname)) preloadSessionDetail();
}
