# Create sessions from durable drafts

Starting a session can take a while: a worktree may have to be checked out and an agent started. The user should be able to type at once, see progress, reload the page or lose the connection, and never lose the first message or start the work twice.

## Decision

A new conversation is a draft with its own session ID from the start. The same ID stays when the platform session is created, so the URL and the sidebar row do not change.

- **A draft costs nothing.** Saving one starts no agent and creates no worktree.
- **The server accepts the whole first message before setup begins.** From then on the composer is free, and follow-ups wait in the queue. The machine and target can no longer change.
- **Setup is never repeated on a guess.** After a restart ocman does not replay a setup whose outcome is unknown. The user can retry setup only if it is certain that it failed before a session was created. Retrying the first message uses the existing session.
- **Failures stay visible.** The message that was not delivered can still be read, copied and retried.
- **Every setup logs its duration, split into phases.** It runs in the background, where no request log reports a slow start. Without the phases, a slow disk, a slow fetch and a wait for other Git work look the same.
- **The browser keeps an offline copy** of what is being typed. The server owns the draft's progress and result.

## Considered and left out

- **Retrying automatically after a lost connection.** It could start a second session for the same message.

## Consequences

Sometimes the user has to decide about a retry that ocman could have guessed right. Setup, first delivery and the queue must all agree on when a session is ready.

Visible dashboards read the list of drafts every few seconds, and finished drafts keep their whole first message, attachments included. An index therefore holds everything the list shows of a finished draft. A new column in the list needs a new index too, or the list reads through those messages again. The browser keeps its known draft objects when a read changes nothing, so the sidebar does not rebuild its rows.
