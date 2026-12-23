// iPadOS scrolls the page to keep a focused field above the keyboard, and can
// leave it scrolled when the keyboard closes or the app is switched away. The
// app shell never scrolls the document itself, so any leftover offset is stale:
// the page looks right but taps land beside their targets.
import { isIOS } from './externalLinks';
import { remoteLog } from './remoteLog';

/** Lets the keyboard animation and WebKit's own viewport update finish first. */
export const VIEWPORT_SETTLE_MS = 350;
/** Smaller differences are browser chrome or the hardware-keyboard shortcut bar. */
const KEYBOARD_MIN_PX = 120;

function keyboardOpen(viewport: VisualViewport): boolean {
  return !!document.activeElement?.matches('input, textarea, select, [contenteditable]')
    && window.innerHeight - viewport.height >= KEYBOARD_MIN_PX;
}

function repair(): void {
  const viewport = window.visualViewport;
  // A pinch-zoomed page is offset on purpose.
  if (!viewport || document.hidden || Math.abs(viewport.scale - 1) > 0.01 || keyboardOpen(viewport)) return;
  const { scrollY } = window;
  const { offsetTop, height } = viewport;
  if (Math.abs(scrollY) < 1 && Math.abs(offsetTop) < 1) return;
  window.scrollTo(0, 0);
  remoteLog.info('Reset a stale viewport offset', { scrollY, offsetTop, height, innerHeight: window.innerHeight });
}

export function installViewportRepair(nav?: Parameters<typeof isIOS>[0]): () => void {
  const viewport = window.visualViewport;
  if (!viewport || !isIOS(nav)) return () => {};
  let timer: ReturnType<typeof setTimeout> | undefined;
  const schedule = () => { clearTimeout(timer); timer = setTimeout(repair, VIEWPORT_SETTLE_MS); };
  document.addEventListener('visibilitychange', schedule);
  document.addEventListener('focusout', schedule);
  window.addEventListener('pageshow', schedule);
  viewport.addEventListener('resize', schedule);
  // This module loads late: the page may already be offset.
  schedule();
  return () => {
    clearTimeout(timer);
    document.removeEventListener('visibilitychange', schedule);
    document.removeEventListener('focusout', schedule);
    window.removeEventListener('pageshow', schedule);
    viewport.removeEventListener('resize', schedule);
  };
}
