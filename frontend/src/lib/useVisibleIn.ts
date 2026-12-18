import { useEffect, useState, type RefObject } from 'react';

/**
 * True while `ref` intersects the visible area of its closest `rootSelector`
 * ancestor (the scroll container; the viewport when none matches). Unlike
 * `useNearViewport` it turns false again when the element scrolls out, so
 * callers can stop polling. Without IntersectionObserver it is always true.
 */
export function useVisibleIn(ref: RefObject<Element | null>, rootSelector: string): boolean {
  const [visible, setVisible] = useState(() => typeof IntersectionObserver === 'undefined');
  useEffect(() => {
    const el = ref.current;
    if (!el || typeof IntersectionObserver === 'undefined') return;
    const io = new IntersectionObserver((entries) => {
      const entry = entries[entries.length - 1];
      if (entry) setVisible(entry.isIntersecting);
    }, { root: el.closest(rootSelector) });
    io.observe(el);
    return () => io.disconnect();
  }, [ref, rootSelector]);
  return visible;
}
