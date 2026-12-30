# Create sessions from durable drafts

Starting a session can take a while: a worktree may have to be checked out and an agent started. The user should be able to type at once, see progress, reload the page or lose the connection, and never lose the first message or start the work twice.

## Decision

A new conversation is a draft with its own session ID from the start. The same ID stays when the platform session is created, so the URL and the sidebar row do not change.

- **A draft costs nothing.** Saving one starts no agent and creates no worktree.
- **The server accepts the whole first message before setup begins.** From then on the composer is free, and follow-ups wait in the queue. The machine and target can no longer change.
- **Setup is never repeated on a guess.** After a restart ocman does not replay a setup whose outcome is unknown. The user can retry setup only if it is certain that it failed before a session was created. Retrying the first message uses the existing session.
- **Failures stay visible.** The message that was not delivered can still be read, copied and retried.
- **The browser keeps an offline copy** of what is being typed. The server owns the draft's progress and result.

## Considered and left out

- **Retrying automatically after a lost connection.** It could start a second session for the same message.

## Consequences

Sometimes the user has to decide about a retry that ocman could have guessed right. Setup, first delivery and the queue must all agree on when a session is ready.
