import { useEffect, useLayoutEffect, useRef } from 'react';

const DOUBLE_ESCAPE_MS = 700;

/**
 * Runs `action` on two Escape presses within 700ms. An Escape that something
 * else handled, such as closing a dialog, does not count.
 */
export function useDoubleEscape(action: (() => void) | undefined, enabled: boolean) {
  const actionRef = useRef(action);
  useLayoutEffect(() => { actionRef.current = action; });
  const active = enabled && !!action;

  useEffect(() => {
    if (!active) return;
    let firstPress: number | null = null;
    const onKey = (event: KeyboardEvent) => {
      const previous = firstPress;
      firstPress = null;
      if (event.key !== 'Escape' || event.defaultPrevented || event.repeat || event.isComposing) return;
      // An open dialog owns Escape even when its own listener runs after this one.
      if (document.querySelector('[role="dialog"][aria-modal="true"]')) return;
      if (previous === null || event.timeStamp - previous > DOUBLE_ESCAPE_MS) {
        firstPress = event.timeStamp;
        return;
      }
      event.preventDefault();
      actionRef.current?.();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [active]);
}
