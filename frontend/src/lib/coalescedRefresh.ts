/**
 * Coalesces event-driven refreshes: a burst of `schedule()` calls within
 * `delayMs` runs `run` once, at most one run is in flight, and a request
 * made during a run queues exactly one follow-up so the result is never
 * older than the last event. Nothing is ever aborted, so bursts of server
 * events no longer end as client-cancelled (499) requests.
 */
export function coalescedRefresh(run: () => Promise<unknown>, delayMs: number) {
  let timer: ReturnType<typeof setTimeout> | undefined;
  let inFlight = false;
  let again = false;

  const now = () => {
    if (timer !== undefined) clearTimeout(timer);
    timer = undefined;
    if (inFlight) {
      again = true;
      return;
    }
    inFlight = true;
    void run().catch(() => {}).finally(() => {
      inFlight = false;
      if (again) {
        again = false;
        schedule();
      }
    });
  };
  const schedule = () => {
    if (timer === undefined && !inFlight) timer = setTimeout(now, delayMs);
    else if (inFlight) again = true;
  };
  const reset = () => {
    if (timer !== undefined) clearTimeout(timer);
    timer = undefined;
    inFlight = false;
    again = false;
  };
  return { schedule, now, reset };
}

// Deadlines by the signal they pass on, so a request can stop its own clock.
const deadlines = new WeakMap<AbortSignal, { pause: () => void; restart: () => void }>();

/** Runs `wait` outside the deadline that `signal` belongs to, which starts over afterwards. */
export async function outsideDeadline(signal: AbortSignal | null | undefined, wait: () => Promise<void>): Promise<void> {
  const deadline = signal ? deadlines.get(signal) : undefined;
  deadline?.pause();
  try {
    await wait();
  } finally {
    deadline?.restart();
  }
}

/**
 * Runs `run` with a signal aborted after `ms` or when `parent` aborts, so a
 * stalled request cannot hold a coalesced refresh in flight forever. A read
 * held by a backend outage gets its full time again (see outsideDeadline).
 */
export async function withDeadline<T>(ms: number, run: (signal: AbortSignal) => Promise<T>, parent?: AbortSignal): Promise<T> {
  const controller = new AbortController();
  const abort = () => controller.abort();
  if (parent?.aborted) abort();
  parent?.addEventListener('abort', abort, { once: true });
  let timer: ReturnType<typeof setTimeout>;
  let settled = false;
  const timeout = new Promise<never>((_, reject) => {
    const arm = () => {
      clearTimeout(timer);
      if (settled) return;
      timer = setTimeout(() => {
        reject(new DOMException('Request timed out. Try again.', 'TimeoutError'));
        abort();
      }, ms);
    };
    arm();
    deadlines.set(controller.signal, { pause: () => clearTimeout(timer), restart: arm });
  });
  try {
    return await Promise.race([run(controller.signal), timeout]);
  } finally {
    settled = true;
    clearTimeout(timer!);
    parent?.removeEventListener('abort', abort);
  }
}
