import { useCallback, useEffect, useState, type RefObject } from 'react';
import { isNearBottom } from './stickyBottom';
import type { ReadingSeekResult } from '../pages/session-detail/readingHistory';

type ReadingPosition = { id: string; offset: number; part?: 'history' | 'request' };
// Store only an anchor, not message content or a pixel position tied to a layout.
const positions = new Map<string, ReadingPosition>();
const messageSelector = '[data-message-id]';
const handoffRequest = '[data-handoff-request]';

export function useThreadReadingPosition(viewportRef: RefObject<HTMLElement | null>, {
  threadKey, seek,
}: { threadKey?: string; seek?: (id: string, signal: AbortSignal) => Promise<ReadingSeekResult> }) {
  const [saved] = useState(() => threadKey ? positions.get(threadKey) : undefined);
  const [restoring, setRestoring] = useState(!!saved);
  const [failed, setFailed] = useState(false);
  const cancel = useCallback(() => { setRestoring(false); setFailed(false); }, []);

  useEffect(() => {
    const viewport = viewportRef.current;
    if (!viewport || !restoring) return;
    viewport.addEventListener('wheel', cancel, { passive: true });
    viewport.addEventListener('touchmove', cancel, { passive: true });
    return () => {
      viewport.removeEventListener('wheel', cancel);
      viewport.removeEventListener('touchmove', cancel);
    };
  }, [viewportRef, restoring, cancel]);

  useEffect(() => {
    const viewport = viewportRef.current;
    if (!viewport || !saved || !restoring || failed) return;
    const controller = new AbortController();
    let requested = false;
    let found = false;
    let frame = 0;
    const restore = () => {
      // The cached tail can be replaced by the authoritative opening snapshot.
      if (!seek || !viewport.clientHeight) return;
      const currentWindow = viewport.querySelector('[data-reading-window]')?.getAttribute('data-reading-window') === saved.id;
      const message = currentWindow && Array.from(viewport.querySelectorAll<HTMLElement>(messageSelector))
        .find(node => node.dataset.messageId === saved.id && node.getClientRects().length > 0);
      if (message) {
        // A newly mounted handoff is collapsed; its old inside-history offset no longer exists.
        const request = saved.part === 'request' ? message.querySelector(handoffRequest) : null;
        const historyCollapsed = saved.part === 'history' && message.querySelector('details.oc-handoff-details:not([open])');
        const offset = historyCollapsed || (saved.part === 'request' && !request) ? 0 : saved.offset;
        viewport.scrollTop += (request ?? message).getBoundingClientRect().top - viewport.getBoundingClientRect().top - offset;
        cancel();
      } else if (found && currentWindow) {
        // The runtime has rendered the fetched window without a visible row.
        if (threadKey) positions.delete(threadKey);
        cancel();
      } else if (!requested) {
        requested = true;
        void seek(saved.id, controller.signal).then(result => {
          if (controller.signal.aborted) return;
          if (result === 'failed') setFailed(true);
          if (result === 'found') {
            found = true;
            schedule();
          }
          if (result === 'missing') {
            if (threadKey) positions.delete(threadKey);
            viewport.scrollTop = viewport.scrollHeight;
            cancel();
          }
        });
      }
    };
    const schedule = () => {
      cancelAnimationFrame(frame);
      frame = requestAnimationFrame(restore);
    };
    const observer = new MutationObserver(() => { if (!found && requested) return; schedule(); });
    observer.observe(viewport, { childList: true, subtree: true });
    const resize = new ResizeObserver(schedule);
    resize.observe(viewport);
    schedule();
    return () => {
      controller.abort();
      observer.disconnect();
      resize.disconnect();
      cancelAnimationFrame(frame);
    };
  }, [viewportRef, saved, restoring, failed, threadKey, seek, cancel]);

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
        const request = message.querySelector(handoffRequest)?.getBoundingClientRect();
        const history = message.querySelector('details.oc-handoff-details[open] > :not(summary)')?.getBoundingClientRect();
        const part = request && request.top <= bounds.top ? 'request' : history && history.top <= bounds.top ? 'history' : undefined;
        const top = part === 'request' && request ? request.top : rect.top;
        positions.set(threadKey, { id: message.dataset.messageId, offset: top - bounds.top, part });
        if (positions.size > 50) positions.delete(positions.keys().next().value!);
        break;
      }
    };
    viewport.addEventListener('scroll', capture, { passive: true });
    return () => viewport.removeEventListener('scroll', capture);
  }, [viewportRef, threadKey, restoring]);

  return { restoring, readingMessageId: restoring ? saved?.id : undefined, startAtTail: !saved, failed, retry: () => setFailed(false), cancel };
}
