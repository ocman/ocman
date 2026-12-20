import { useCallback, useLayoutEffect, useRef, type MouseEvent } from 'react';

export function useSidebarHintFocus(open: boolean, toggleSidebar: () => void) {
  const opener = useRef<HTMLButtonElement | null>(null);

  function openFromHint(event: MouseEvent<HTMLButtonElement>) {
    opener.current = event.currentTarget;
    toggleSidebar();
  }

  // The sidebar may mount lazily after the overlay has opened.
  const focusSidebar = useCallback((button: HTMLButtonElement | null) => {
    if (open && opener.current) button?.focus({ preventScroll: true });
  }, [open]);

  useLayoutEffect(() => {
    if (open || !opener.current) return;
    // Let the browser apply the removal of inert before focusing the opener.
    const frame = requestAnimationFrame(() => {
      const button = opener.current;
      opener.current = null;
      if (button?.isConnected) button.focus({ preventScroll: true });
    });
    return () => cancelAnimationFrame(frame);
  }, [open]);

  return { openFromHint, focusSidebar };
}
