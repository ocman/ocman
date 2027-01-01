import { useLayoutEffect } from 'react';

/**
 * Dismiss on Escape before the key reaches the composer, where it would count
 * towards stopping the running turn.
 */
export function useDismissOnEscape(onClose: () => void, enabled = true) {
  useLayoutEffect(() => {
    if (!enabled) return;
    function dismiss(event: KeyboardEvent) {
      if (event.key !== 'Escape' || event.defaultPrevented) return;
      event.preventDefault();
      onClose();
    }
    window.addEventListener('keydown', dismiss, true);
    return () => window.removeEventListener('keydown', dismiss, true);
  }, [onClose, enabled]);
}
