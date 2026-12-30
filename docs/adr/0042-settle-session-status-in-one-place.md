# Settle session status in one place

Whether a session is running, finished, failed or interrupted decides its indicator, its queue, its notifications and when it can be cleaned up. Stored messages alone cannot tell: an unfinished message looks the same for a running turn and for one whose agent has crashed.

## Decision

One function, `db.SettleSessionStatus`, combines what the agent reports with what the stored messages say. Everything else uses its result.

- **Only the agent can say that a turn is running.** Stored messages can only show how a turn ended.
- **An unfinished turn without a running agent is interrupted,** not busy.
- **Live status is not saved.** After a restart it is read again from the running agents.
- **Status is a fixed set of values,** shared by the backend and the frontend.
- **Background work does not make a session busy.** Background commands and child agents are shown separately.
- **The browser shows the server's status.** It has no grace periods and does not hold on to "busy".

## Considered and left out

- **Guessing from the shape of the last message.** Five places did this. One turn can contain several assistant messages, and a missing end marker does not mean that work is running, so crashed turns appeared busy forever.
- **Hiding the errors in the browser.** Delayed badges and a "busy" that lingered worked around the guess and are no longer needed.

## Consequences

Every platform has to report the start and end of its turns. When ocman cannot observe an agent, the status can briefly be `interrupted` until contact is restored.
