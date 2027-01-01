import { useEffect, useLayoutEffect, useRef } from 'react';
import type { RefObject } from 'react';

const DOUBLE_ESCAPE_MS = 700;

/**
 * Runs `action` on two Escape presses within 700ms. An Escape that something
 * else handled, or that is pressed while a dialog or phone panel covers the
 * composer, does not count.
 */
export function useDoubleEscape(action: (() => void) | undefined, enabled: boolean, composer: RefObject<HTMLElement | null>) {
  const actionRef = useRef(action);
  useLayoutEffect(() => { actionRef.current = action; });
  const active = enabled && !!action;

  useEffect(() => {
    if (!active) return;
    let firstPress: number | null = null;
    let previous: number | null = null;
    let covered = false;
    // Sees every key before an overlay can stop it or close itself, so a key
    // that an overlay claims always breaks the sequence.
    const onCapture = () => {
      previous = firstPress;
      firstPress = null;
      covered = !!document.querySelector('[role="dialog"][aria-modal="true"]') || !!composer.current?.closest('[inert]');
    };
    const onKey = (event: KeyboardEvent) => {
      if (event.key !== 'Escape' || covered || event.defaultPrevented || event.repeat || event.isComposing) return;
      if (previous === null || event.timeStamp - previous > DOUBLE_ESCAPE_MS) {
        firstPress = event.timeStamp;
        return;
      }
      event.preventDefault();
      actionRef.current?.();
    };
    window.addEventListener('keydown', onCapture, true);
    window.addEventListener('keydown', onKey);
    return () => {
      window.removeEventListener('keydown', onCapture, true);
      window.removeEventListener('keydown', onKey);
    };
  }, [active, composer]);
}
