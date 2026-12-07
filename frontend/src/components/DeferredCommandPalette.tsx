import { lazy, Suspense, type ReactNode } from 'react';
import { useUiStore } from '../lib/uiStore';
import { useMountOnFirstOpen } from '../lib/useMountOnFirstOpen';
import { ErrorBoundary } from './ErrorBoundary';
import { Modal } from './Modal';
import { ModalHeader } from './ModalHeader';
import { LoadingState } from './LoadingState';

const CommandPalette = lazy(() => import('./CommandPalette').then(m => ({ default: m.CommandPalette })));

export function DeferredCommandPalette() {
  const open = useUiStore(s => s.paletteOpen);
  const close = useUiStore(s => s.closePalette);
  // Plugin actions can open their own dialog as the palette closes.
  const mounted = useMountOnFirstOpen(open);
  if (!mounted) return null;
  const overlay = (title: string, content: ReactNode) => open ? (
    <Modal label={title} onClose={close}>
      <ModalHeader title={title} onClose={close} closeLabel="Close command palette" />
      {content}
    </Modal>
  ) : null;
  return (
    <ErrorBoundary name="command-palette" fallback={overlay('Command palette unavailable', <p>Refresh the page to try again.</p>)}>
      <Suspense fallback={overlay('Command palette', <LoadingState>Loading commands…</LoadingState>)}><CommandPalette /></Suspense>
    </ErrorBoundary>
  );
}
