import { useEffect, useRef, useState, type RefObject } from 'react';
import { isNearBottom } from './stickyBottom';

type ReadingPosition = { id: string; offset: number };
// Store only an anchor, not message content or a pixel position tied to a layout.
const positions = new Map<string, ReadingPosition>();
const messageSelector = '[data-message-id]';

export function useThreadReadingPosition(viewportRef: RefObject<HTMLElement | null>, {
  threadKey, oldestMessageId, hasMore, loadingMore, onLoadMore,
}: { threadKey?: string; oldestMessageId?: string; hasMore?: boolean; loadingMore?: boolean; onLoadMore?: () => void }) {
  const [saved] = useState(() => threadKey ? positions.get(threadKey) : undefined);
  const [restoring, setRestoring] = useState(!!saved);
  const requested = useRef(new Set<string | undefined>());

  useEffect(() => {
    const viewport = viewportRef.current;
    if (!viewport || !saved || !restoring) return;
    let frame = 0;
    const restore = () => {
      if (!viewport.clientHeight) return;
      const message = Array.from(viewport.querySelectorAll<HTMLElement>(messageSelector))
        .find(node => node.dataset.messageId === saved.id && node.getClientRects().length > 0);
      if (message) {
        viewport.scrollTop += message.getBoundingClientRect().top - viewport.getBoundingClientRect().top - saved.offset;
        setRestoring(false);
      } else if (onLoadMore && !loadingMore) {
        if (hasMore && !requested.current.has(oldestMessageId)) {
          requested.current.add(oldestMessageId);
          onLoadMore();
        } else {
          if (threadKey) positions.delete(threadKey);
          viewport.scrollTop = viewport.scrollHeight;
          setRestoring(false);
        }
      }
    };
    const schedule = () => {
      cancelAnimationFrame(frame);
      frame = requestAnimationFrame(restore);
    };
    const cancel = () => setRestoring(false);
    const observer = new MutationObserver(schedule);
    observer.observe(viewport, { childList: true, subtree: true });
    const resize = new ResizeObserver(schedule);
    resize.observe(viewport);
    viewport.addEventListener('wheel', cancel, { passive: true });
    viewport.addEventListener('touchmove', cancel, { passive: true });
    schedule();
    return () => {
      observer.disconnect();
      resize.disconnect();
      cancelAnimationFrame(frame);
      viewport.removeEventListener('wheel', cancel);
      viewport.removeEventListener('touchmove', cancel);
    };
  }, [viewportRef, saved, restoring, threadKey, oldestMessageId, hasMore, loadingMore, onLoadMore]);

  useEffect(() => {
    const viewport = viewportRef.current;
    if (!viewport || !threadKey || restoring) return;
    const capture = () => {
      if (!viewport.clientHeight) return;
      const { scrollTop, scrollHeight, clientHeight } = viewport;
      if (isNearBottom({ scrollTop, scrollHeight, clientHeight })) {
        positions.delete(threadKey);
        return;
      }
      const bounds = viewport.getBoundingClientRect();
      for (const message of viewport.querySelectorAll<HTMLElement>(messageSelector)) {
        const rect = message.getBoundingClientRect();
        if (!message.dataset.messageId || rect.bottom <= bounds.top || rect.top >= bounds.bottom || !rect.height) continue;
        positions.delete(threadKey);
        positions.set(threadKey, { id: message.dataset.messageId, offset: rect.top - bounds.top });
        if (positions.size > 50) positions.delete(positions.keys().next().value!);
        break;
      }
    };
    viewport.addEventListener('scroll', capture, { passive: true });
    return () => viewport.removeEventListener('scroll', capture);
  }, [viewportRef, threadKey, restoring]);

  return { restoring, startAtTail: !saved };
}
