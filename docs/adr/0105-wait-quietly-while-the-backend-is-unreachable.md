# Wait quietly while the backend is unreachable

When the backend was down, most panels on a dashboard page showed their own red error. One cause looked like many problems, and every panel had to be retried or waited for separately.

## Decision

One liveness check decides whether the backend is down, and one calm notice says so.

- **A probe decides, not the failed request.** When a request cannot connect or gets a 5xx answer, or the event stream drops or goes silent, the dashboard asks `/api/auth/me` for a sign of life. That endpoint is cheap, needs no login and answers 503 until the application serves requests. If it answers, the original error is shown as usual, because only that endpoint failed.
- **Reads wait.** During an outage, `GET` requests are held and sent again when the backend is back. Panels therefore keep their last data or their loading state. This happens in the shared request function, so panels need no code for it. Request deadlines start over after the outage.
- **Writes fail at once and are never repeated.** The user must see that an action did not happen, and it must not run unexpectedly later.
- **One notice.** After two failed probes in a row a small "Offline" notice appears, so a short interruption shows nothing. Probes that fail while the page is hidden do not count. It disappears by itself.
- **Recovery is quick.** The probe repeats two seconds after the last one finished, during an outage only. Any answer from the backend ends the outage, not only the probe's. Then held reads continue and the live streams reconnect without waiting out their backoff.

The monitor runs while the app shell is open. Sign-in and first-run checks before that keep their own retries.

## Considered and left out

- **Pausing React Query only.** Many panels turn off its retries or load data without it, so they would still show errors.
- **Probing all the time.** The event stream already notices a lost connection, so a permanent poll would only add load.
- **Using `/api/startup`.** It stays `starting` during a long data conversion, while parts of the dashboard already work.

## Consequences

Code that loads data with a plain `fetch` does not take part and has to use the shared request functions. Plugin pages that read through `POST` requests still show their own errors. How polls slow down when the backend is overloaded is in [0065](0065-reduce-work-when-the-backend-is-overloaded.md).
