import * as Toast from '@radix-ui/react-toast';
import { probeBackend, useBackendStatus } from '../lib/backendStatus';
import { Button } from './Control';
import { PromptToast, PromptToastHeading, PromptToastBody, PromptToastActions, PromptToastViewport } from './PromptToast';

function probe() {
  void probeBackend();
}

type Props = {
  /** Render regardless of the store (AuthGate's boot timeout). */
  force?: boolean;
  onRetry?: () => void;
};

/**
 * The one notice shown while the backend is unreachable: reads wait for its
 * return, so panels keep their last data instead of each showing an error. It
 * cannot be dismissed; it closes itself once the backend answers again.
 */
export function BackendStatusBanner({ force = false, onRetry = probe }: Props) {
  const unreachable = useBackendStatus((s) => s.unreachable);
  if (!force && !unreachable) return null;
  return (
    <Toast.Provider swipeDirection="right" duration={Infinity}>
      <PromptToast type="background" data-tone="warning" data-testid="backend-status-banner" open duration={Infinity}>
        <PromptToastHeading>Offline</PromptToastHeading>
        <PromptToastBody>Can't reach ocman. Reconnecting automatically…</PromptToastBody>
        <PromptToastActions label="Backend connection actions">
          <Toast.Action asChild altText="Retry connecting to the backend" onClick={(e) => { e.preventDefault(); onRetry(); }}>
            <Button type="button" size="small" variant="accent">Retry</Button>
          </Toast.Action>
        </PromptToastActions>
      </PromptToast>
      <PromptToastViewport />
    </Toast.Provider>
  );
}
