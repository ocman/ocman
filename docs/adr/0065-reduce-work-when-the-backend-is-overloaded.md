# Reduce work when the backend is overloaded

When the backend was overloaded, the dashboard made it worse. It repeated requests that had timed out, most polls had no time limit, and all of them kept their normal pace while requests failed.

## Decision

The dashboard and the backend both do less while things fail.

- **Permanent polls share one helper.** It stops a request after 30 seconds, and after repeated failures doubles the wait up to one minute. A success restores the normal pace.
- **Recovery is quick.** Failing polls run again at once when the user returns to the page or the event stream reconnects.
- **Requests the user is waiting for have no such limit,** because they can be slow for good reasons.
- **The backend combines work.** While it reads a session's state, it keeps only the latest waiting request and drops older ones.
- **Unchanged data is not recalculated.** An update to one message does not rebuild summaries it cannot affect.
- **Reconnects wait longer each time,** with some variation so that they do not all happen together.
- **Durability stays the same.** No database setting is weakened to save work.

## Consequences

After a failure, some information on the page can be up to a minute older than usual. New permanent polls have to use the shared helper. Limits and measurements are in [Conversation load resilience](../other/backend-load-resilience.md).
