import { useEffect, useState } from 'react';
import { quotaPeriodStart } from './subscriptionBurndown';

/** Percentage of a quota period that has passed, or undefined when its start is unknown or its reset is over. */
export function useQuotaElapsed(name: string, resetsAt: string | undefined): number | undefined {
  const [now, setNow] = useState(() => Date.now());
  const reset = resetsAt ? Date.parse(resetsAt) : NaN;
  const start = Number.isFinite(reset) ? quotaPeriodStart(name, reset) : undefined;
  const isKnown = start !== undefined;

  useEffect(() => {
    if (!isKnown) return;
    const timer = setInterval(() => setNow(Date.now()), 60_000);
    return () => clearInterval(timer);
  }, [isKnown]);

  return start !== undefined && reset > now ? Math.max(0, 100 * (now - start) / (reset - start)) : undefined;
}
