import { useCallback, useRef, useState, type ReactNode } from 'react';
import { createPortal } from 'react-dom';
import { ConfirmContext, type Confirm, type ConfirmOptions } from '../lib/useConfirm';
import { Button } from './Control';
import { Modal } from './Modal';
import { ModalFooter } from './ModalFooter';
import { ModalHeader } from './ModalHeader';

type Pending = ConfirmOptions & { settle: (confirmed: boolean) => void };

export function ConfirmProvider({ children }: { children: ReactNode }) {
  const [pending, setPending] = useState<Pending | null>(null);
  const current = useRef<Pending | null>(null);
  const confirm = useCallback<Confirm>((options) => new Promise<boolean>((resolve) => {
    const { signal } = options;
    // A cancelled request never opens, and so cannot supersede the open one.
    if (signal?.aborted) { resolve(false); return; }
    // A newer request supersedes an unanswered one, which counts as cancelled.
    current.current?.settle(false);
    const abort = () => next.settle(false);
    const next: Pending = { ...options, settle: (confirmed) => {
      if (current.current !== next) return;
      signal?.removeEventListener('abort', abort);
      current.current = null;
      setPending(null);
      resolve(confirmed);
    } };
    signal?.addEventListener('abort', abort, { once: true });
    current.current = next;
    setPending(next);
  }), []);
  return <ConfirmContext.Provider value={confirm}>
    {children}
    {pending && createPortal(<Modal label={pending.title} onClose={() => pending.settle(false)}>
      <ModalHeader title={pending.title} description={pending.description} onClose={() => pending.settle(false)} closeLabel="Close" />
      {pending.details}
      <ModalFooter label="Confirmation actions">
        <Button data-autofocus={pending.destructive ? '' : undefined} onClick={() => pending.settle(false)}>{pending.cancelLabel ?? 'Cancel'}</Button>
        <Button data-autofocus={!pending.destructive ? '' : undefined} variant={pending.destructive ? 'danger' : 'accent'} onClick={() => pending.settle(true)}>{pending.confirmLabel}</Button>
      </ModalFooter>
    </Modal>, document.body)}
  </ConfirmContext.Provider>;
}
