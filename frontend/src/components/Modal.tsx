import { useContext, useLayoutEffect, useRef } from 'react';
import type { ReactNode } from 'react';
import { ModalReturnFocusContext } from './ModalReturnFocusContext';
import './Modal.css';

const FOCUSABLE = [
  'a[href]',
  'button:not([disabled])',
  'input:not([disabled])',
  'select:not([disabled])',
  'textarea:not([disabled])',
  'summary',
  '[tabindex]:not([tabindex="-1"])',
].join(',');

function focusableItems(dialog: HTMLElement) {
  return Array.from(dialog.querySelectorAll<HTMLElement>(FOCUSABLE)).filter((item) => !item.matches(':disabled') && !item.closest('[hidden]')
    // Roving widgets park non-current items at tabindex=-1; they are not tab stops.
    && item.getAttribute('tabindex') !== '-1');
}

export function Modal({
  children,
  onClose,
  canClose = true,
  label,
  fitVisualViewport,
  backdropClassName = 'oc-modal-backdrop',
  dialogClassName = 'oc-modal',
  backdropTestId,
  dialogTestId,
}: {
  children: ReactNode;
  onClose: () => void;
  canClose?: boolean;
  label: string;
  /** Match the visible area when an on-screen keyboard resizes or pans it. */
  fitVisualViewport?: boolean;
  /** Defaults to the themed centered dialog in Modal.css. */
  backdropClassName?: string;
  dialogClassName?: string;
  backdropTestId?: string;
  dialogTestId?: string;
}) {
  const backdropRef = useRef<HTMLDivElement>(null);
  const dialogRef = useRef<HTMLDivElement>(null);
  const returnFocusRef = useContext(ModalReturnFocusContext);

  useLayoutEffect(() => {
    const backdrop = backdropRef.current;
    const viewport = window.visualViewport;
    if (!fitVisualViewport || !backdrop || !viewport) return;
    const position = () => {
      backdrop.style.top = viewport.scale === 1 ? `${viewport.offsetTop}px` : '';
      backdrop.style.height = viewport.scale === 1 ? `${viewport.height}px` : '';
    };
    position();
    viewport.addEventListener('resize', position);
    viewport.addEventListener('scroll', position);
    return () => {
      viewport.removeEventListener('resize', position);
      viewport.removeEventListener('scroll', position);
      backdrop.style.top = '';
      backdrop.style.height = '';
    };
  }, [fitVisualViewport]);

  // Attach in the commit that shows the dialog: a passive effect runs later and
  // drops an Escape pressed in between.
  useLayoutEffect(() => {
    function onKey(event: KeyboardEvent) {
      const focusedDialog = document.activeElement?.closest('[role="dialog"]');
      if (focusedDialog && focusedDialog !== dialogRef.current) return;
      if (event.key !== 'Escape' || !canClose) return;
      // Consumed here, so it does not count towards stopping the running turn.
      event.preventDefault();
      onClose();
    }
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [canClose, onClose]);

  // Focus management, once per open:
  //  - move focus into the dialog (unless a child grabbed it already,
  //    e.g. via autoFocus),
  //  - mark everything behind the dialog `inert`, which is the platform's
  //    own way of removing background content from the tab order, the
  //    a11y tree and pointer events — no hand-rolled trap needed for it,
  //  - hand focus back to the owner's target or the opener on close.
  useLayoutEffect(() => {
    const backdrop = backdropRef.current;
    const dialog = dialogRef.current;
    if (!backdrop || !dialog) return;
    const returnTarget = returnFocusRef?.current ?? document.activeElement as HTMLElement | null;

    const inerted: HTMLElement[] = [];
    for (let node: HTMLElement | null = backdrop; node && node !== document.body; node = node.parentElement) {
      for (const sibling of Array.from(node.parentElement?.children ?? [])) {
        if (sibling === node || !(sibling instanceof HTMLElement)) continue;
        if (sibling.matches('[data-prompt-toast-viewport]') || sibling.querySelector('[data-prompt-toast-viewport]')) continue;
        if (sibling.hasAttribute('inert')) continue;
        sibling.setAttribute('inert', '');
        inerted.push(sibling);
      }
    }

    if (!dialog.contains(document.activeElement)) {
      // `data-autofocus` marks the default control. React's autoFocus is
      // not enough: a closing sibling modal can restore focus after it.
      const items = focusableItems(dialog);
      (items.find((item) => item.hasAttribute('data-autofocus')) ?? items[0] ?? dialog).focus();
    }

    return () => {
      // Un-inert before restoring focus: an inert element can't take focus.
      // Do this in the layout cleanup so a replacement view can claim focus
      // in the same commit, after the outgoing dialog releases it.
      for (const node of inerted) node.removeAttribute('inert');
      if (returnTarget?.isConnected) returnTarget.focus({ preventScroll: true });
    };
  }, [returnFocusRef]);

  // `inert` keeps Tab out of the background, but the browser would still
  // step from the last control into its own UI and back into the page.
  // Cycling within the dialog keeps a keyboard user inside it.
  function onKeyDown(event: React.KeyboardEvent) {
    if (event.key !== 'Tab') return;
    const dialog = dialogRef.current;
    if (!dialog) return;
    const items = focusableItems(dialog);
    if (items.length === 0) {
      event.preventDefault();
      dialog.focus();
      return;
    }
    const first = items[0];
    const last = items[items.length - 1];
    const active = document.activeElement;
    if (event.shiftKey && (active === first || active === dialog)) {
      event.preventDefault();
      last.focus();
    } else if (!event.shiftKey && active === last) {
      event.preventDefault();
      first.focus();
    }
  }

  return (
    <div
      ref={backdropRef}
      className={backdropClassName}
      data-testid={backdropTestId}
      onClick={() => canClose && onClose()}
      onKeyDown={onKeyDown}
    >
      <div
        ref={dialogRef}
        className={dialogClassName}
        role="dialog"
        aria-modal="true"
        aria-label={label}
        data-testid={dialogTestId}
        // Focus target when the dialog holds nothing focusable. Never
        // shows a ring: it is a container, not a control.
        tabIndex={-1}
        style={{ outline: 'none' }}
        onClick={(event) => event.stopPropagation()}
      >
        {children}
      </div>
    </div>
  );
}
