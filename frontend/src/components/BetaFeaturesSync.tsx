import { useEffect } from 'react';
import { useBetaFeatures } from '../lib/betaFeatures';
import { withDeadline } from '../lib/coalescedRefresh';
import { POLL_TIMEOUT_MS } from '../lib/resilientPolling';
import { startVisiblePolling } from '../lib/visiblePolling';

/** The backend owns beta opt-ins. Never adopt the retired browser-local flag. */
export function BetaFeaturesSync() {
  useEffect(() => {
    return startVisiblePolling(async () => {
      await withDeadline(POLL_TIMEOUT_MS, (signal) => useBetaFeatures.getState().load(signal));
      // The store keeps the failure for its readers; polling backs off on it.
      if (useBetaFeatures.getState().error) throw new Error('Could not load beta features');
    }, 10_000);
  }, []);
  return null;
}
